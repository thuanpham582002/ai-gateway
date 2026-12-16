// Copyright Envoy AI Gateway Authors
// SPDX-License-Identifier: Apache-2.0
// The full text of the Apache license is available in the LICENSE file at
// the root of the repo.

package extproc

import (
	"bytes"
	"log/slog"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/envoyproxy/ai-gateway/internal/internalapi"
)

const (
	// dynamoWorkerInstanceIDHeaderKey is set by the Dynamo-mode EPP, which routes to a
	// Dynamo frontend that applies the cache salt itself. Its presence means the request is
	// not on a standalone EPP route.
	dynamoWorkerInstanceIDHeaderKey = "x-dynamo-worker-instance-id"
	// tenantIDHeaderKey carries the tenant injected by the inference ext_authz (regional-auth).
	tenantIDHeaderKey = "x-tenant-id"
	// cacheSaltField is the vLLM request field that namespaces prefix-cache blocks.
	cacheSaltField = "cache_salt"
	// dynamoCacheSaltPrefix is the value prefix the standalone EPP injects: "dynamo-cache-salt:<tenant>".
	dynamoCacheSaltPrefix = "dynamo-cache-salt:"
)

// preserveStandaloneEPPCacheSalt re-applies the tenant cache salt that a standalone EPP
// injected into the request body.
//
// The upstream filter replays the request body captured at the router filter, which runs
// before the EPP filter. Whenever it answers with CONTINUE_AND_REPLACE (model name override,
// forced stream usage, policies, retries, backend body mutations), that replay drops the
// "cache_salt" the EPP added, and the workers then store and look up prefix-cache blocks
// without the tenant namespace the EPP scores against, so KV-cache-aware routing never hits.
//
// It only acts on standalone EPP routes: the upstream request carries the EPP destination
// header and no Dynamo worker instance header. The tenant comes from the upstream request
// headers, falling back to the headers seen at the router filter. A body that already has the
// expected salt is returned unchanged.
func preserveStandaloneEPPCacheSalt(bodyMutation *extprocv3.BodyMutation, upstreamHeaders *corev3.HeaderMap, requestHeaders map[string]string, logger *slog.Logger) *extprocv3.BodyMutation {
	if bodyMutation == nil || upstreamHeaders == nil {
		return bodyMutation
	}
	body := bodyMutation.GetBody()
	if len(bytes.TrimSpace(body)) == 0 {
		return bodyMutation
	}

	var hasEndpoint, hasDynamoWorker bool
	var tenant string
	for _, h := range upstreamHeaders.GetHeaders() {
		value := strings.TrimSpace(headerValueString(h))
		switch {
		case strings.EqualFold(h.GetKey(), internalapi.EndpointPickerHeaderKey):
			hasEndpoint = hasEndpoint || value != ""
		case strings.EqualFold(h.GetKey(), dynamoWorkerInstanceIDHeaderKey):
			hasDynamoWorker = hasDynamoWorker || value != ""
		case strings.EqualFold(h.GetKey(), tenantIDHeaderKey):
			if tenant == "" {
				tenant = value
			}
		}
	}
	if !hasEndpoint || hasDynamoWorker {
		return bodyMutation
	}
	if tenant == "" {
		for k, v := range requestHeaders {
			if strings.EqualFold(k, tenantIDHeaderKey) {
				if tenant = strings.TrimSpace(v); tenant != "" {
					break
				}
			}
		}
	}
	if tenant == "" {
		return bodyMutation
	}

	salt := dynamoCacheSaltPrefix + tenant
	if existing := gjson.GetBytes(body, cacheSaltField); existing.Type == gjson.String && existing.String() == salt {
		return bodyMutation
	}
	salted, err := sjson.SetBytesOptions(body, cacheSaltField, salt, &sjson.Options{})
	if err != nil {
		logger.Warn("failed to restore standalone EPP cache_salt on the replayed request body", slog.Any("error", err))
		return bodyMutation
	}
	return &extprocv3.BodyMutation{Mutation: &extprocv3.BodyMutation_Body{Body: salted}}
}

// headerValueString returns the header value, preferring RawValue as Envoy sends it.
func headerValueString(h *corev3.HeaderValue) string {
	if raw := h.GetRawValue(); len(raw) > 0 {
		return string(raw)
	}
	return h.GetValue()
}
