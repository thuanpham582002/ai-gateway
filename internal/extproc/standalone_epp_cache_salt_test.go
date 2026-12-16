// Copyright Envoy AI Gateway Authors
// SPDX-License-Identifier: Apache-2.0
// The full text of the Apache license is available in the LICENSE file at
// the root of the repo.

package extproc

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/envoyproxy/ai-gateway/internal/apischema/openai"
	"github.com/envoyproxy/ai-gateway/internal/bodymutator"
	"github.com/envoyproxy/ai-gateway/internal/filterapi"
	"github.com/envoyproxy/ai-gateway/internal/internalapi"
)

func cacheSaltHeaders(kv ...string) *corev3.HeaderMap {
	m := &corev3.HeaderMap{}
	for i := 0; i+1 < len(kv); i += 2 {
		m.Headers = append(m.Headers, &corev3.HeaderValue{Key: kv[i], RawValue: []byte(kv[i+1])})
	}
	return m
}

func bodyMut(b string) *extprocv3.BodyMutation {
	return &extprocv3.BodyMutation{Mutation: &extprocv3.BodyMutation_Body{Body: []byte(b)}}
}

func Test_preserveStandaloneEPPCacheSalt(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	const body = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	const tenant = "f07112b4-dae0-4bbf-bb24-1f34ec7de693"
	const want = "dynamo-cache-salt:" + tenant

	t.Run("standalone EPP route with tenant on upstream headers restores the salt", func(t *testing.T) {
		in := bodyMut(body)
		out := preserveStandaloneEPPCacheSalt(in, cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "X-Tenant-Id", " "+tenant+" "), nil, logger)
		require.Equal(t, want, gjson.GetBytes(out.GetBody(), "cache_salt").String())
		require.Equal(t, "m", gjson.GetBytes(out.GetBody(), "model").String())
		require.Equal(t, body, string(in.GetBody()), "the input body must not be modified in place: it is the retry snapshot")
	})

	t.Run("tenant falls back to router-filter request headers", func(t *testing.T) {
		out := preserveStandaloneEPPCacheSalt(bodyMut(body), cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000"), map[string]string{"x-tenant-id": tenant}, logger)
		require.Equal(t, want, gjson.GetBytes(out.GetBody(), "cache_salt").String())
	})

	t.Run("client or stale salt is replaced by the tenant salt", func(t *testing.T) {
		out := preserveStandaloneEPPCacheSalt(bodyMut(`{"model":"m","cache_salt":"other"}`), cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "x-tenant-id", tenant), nil, logger)
		require.Equal(t, want, gjson.GetBytes(out.GetBody(), "cache_salt").String())
	})

	t.Run("body already carrying the expected salt is returned as is", func(t *testing.T) {
		in := bodyMut(`{"model":"m","cache_salt":"` + want + `"}`)
		out := preserveStandaloneEPPCacheSalt(in, cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "x-tenant-id", tenant), nil, logger)
		require.Same(t, in, out)
	})

	for _, tc := range []struct {
		name    string
		in      *extprocv3.BodyMutation
		headers *corev3.HeaderMap
		reqHdrs map[string]string
	}{
		{name: "dynamo-mode EPP (worker instance header) is left alone", in: bodyMut(body), headers: cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "x-dynamo-worker-instance-id", "42", "x-tenant-id", tenant)},
		{name: "no EPP destination header (not an InferencePool route)", in: bodyMut(body), headers: cacheSaltHeaders("x-tenant-id", tenant)},
		{name: "empty EPP destination header", in: bodyMut(body), headers: cacheSaltHeaders(internalapi.EndpointPickerHeaderKey, " ", "x-tenant-id", tenant)},
		{name: "no tenant anywhere", in: bodyMut(body), headers: cacheSaltHeaders(internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000"), reqHdrs: map[string]string{"x-tenant-id": " "}},
		{name: "empty body", in: bodyMut("  "), headers: cacheSaltHeaders(internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "x-tenant-id", tenant)},
		{name: "nil upstream headers", in: bodyMut(body)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Same(t, tc.in, preserveStandaloneEPPCacheSalt(tc.in, tc.headers, tc.reqHdrs, logger))
		})
	}

	t.Run("nil body mutation", func(t *testing.T) {
		require.Nil(t, preserveStandaloneEPPCacheSalt(nil, cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "x-tenant-id", tenant), nil, logger))
	})
}

// Test_upstreamProcessor_ProcessRequestHeaders_StandaloneEPPCacheSalt checks the wiring: on a
// CONTINUE_AND_REPLACE replay (here a translator body, as with modelNameOverride) the body sent
// upstream carries the tenant salt and content_length is stamped from the salted body.
func Test_upstreamProcessor_ProcessRequestHeaders_StandaloneEPPCacheSalt(t *testing.T) {
	const tenant = "f07112b4-dae0-4bbf-bb24-1f34ec7de693"
	newProcessor := func(t *testing.T) *chatCompletionProcessorUpstreamFilter {
		someBody := bodyFromModel(t, "some-model", false, nil)
		var expBody openai.ChatCompletionRequest
		require.NoError(t, json.Unmarshal(someBody, &expBody))
		overridden := []byte(`{"model":"backend-model","messages":[{"role":"user","content":"hi"}]}`)
		return &chatCompletionProcessorUpstreamFilter{
			parent: &chatCompletionProcessorRouterFilter{
				config:                 &filterapi.RuntimeConfig{},
				logger:                 slog.Default(),
				originalRequestBodyRaw: someBody,
				originalRequestBody:    &expBody,
				originalModel:          "some-model",
			},
			requestHeaders: map[string]string{":path": "/v1/chat/completions", internalapi.ModelNameHeaderKeyDefault: "some-model"},
			metrics:        &mockMetrics{},
			translator:     &mockTranslator{t: t, expRequestBody: &expBody, retBodyMutation: overridden},
			handler:        &mockBackendAuthHandler{},
			bodyMutator:    bodymutator.NewBodyMutator(nil, someBody),
		}
	}

	t.Run("standalone EPP route", func(t *testing.T) {
		resp, err := newProcessor(t).ProcessRequestHeaders(t.Context(), cacheSaltHeaders(
			internalapi.EndpointPickerHeaderKey, "10.0.0.7:8000", "x-tenant-id", tenant))
		require.NoError(t, err)
		common := resp.Response.(*extprocv3.ProcessingResponse_RequestHeaders).RequestHeaders.Response
		require.Equal(t, extprocv3.CommonResponse_CONTINUE_AND_REPLACE, common.Status)
		sent := common.BodyMutation.GetBody()
		require.Equal(t, "dynamo-cache-salt:"+tenant, gjson.GetBytes(sent, "cache_salt").String())
		require.Equal(t, "backend-model", gjson.GetBytes(sent, "model").String())
		cl := resp.DynamicMetadata.Fields[internalapi.AIGatewayFilterMetadataNamespace].GetStructValue().Fields["content_length"].GetNumberValue()
		require.Equal(t, float64(len(sent)), cl, "content_length must be stamped from the salted body")
	})

	t.Run("non-EPP route keeps the translator body", func(t *testing.T) {
		resp, err := newProcessor(t).ProcessRequestHeaders(t.Context(), cacheSaltHeaders("x-tenant-id", tenant))
		require.NoError(t, err)
		common := resp.Response.(*extprocv3.ProcessingResponse_RequestHeaders).RequestHeaders.Response
		require.False(t, gjson.GetBytes(common.BodyMutation.GetBody(), "cache_salt").Exists())
	})
}
