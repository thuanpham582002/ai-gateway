// Copyright Envoy AI Gateway Authors
// SPDX-License-Identifier: Apache-2.0
// The full text of the Apache license is available in the LICENSE file at
// the root of the repo.

package extproc

import (
	"github.com/envoyproxy/ai-gateway/internal/endpointspec"
	"github.com/envoyproxy/ai-gateway/internal/filterapi"
)

// policyTransportFor selects where an inference policy merges its platform
// prompt for an endpoint, given the backend schema the request body was
// translated to. Operations not listed keep field-based detection.
func policyTransportFor[EndpointSpecT any](schema filterapi.APISchemaName) inferencePolicyTransport {
	var spec EndpointSpecT
	switch any(spec).(type) {
	case endpointspec.ResponsesEndpointSpec, endpointspec.ResponsesCompactEndpointSpec:
		if schema == filterapi.APISchemaOpenAI || schema == filterapi.APISchemaAzureOpenAI || schema == filterapi.APISchemaAWSOpenAI {
			return policyTransportResponses
		}
	case endpointspec.ResponsesInputTokensEndpointSpec:
		// Count the input the model would actually receive, platform prompt included.
		if schema == filterapi.APISchemaOpenAI || schema == filterapi.APISchemaAzureOpenAI {
			return policyTransportResponses
		}
	case endpointspec.MessagesCountTokensEndpointSpec:
		// Count the input the model would actually receive, platform prompt included. AWS
		// wraps the Anthropic body in a Bedrock CountTokens envelope, so it keeps
		// field-based detection and a bound policy fails closed.
		if schema == filterapi.APISchemaAnthropic || schema == filterapi.APISchemaGCPAnthropic {
			return policyTransportAnthropic
		}
	case endpointspec.TokenizeEndpointSpec:
		// Tokenizer operations have no prompt the policy could govern.
		return policyTransportNone
	case endpointspec.MessagesEndpointSpec:
		switch schema {
		case filterapi.APISchemaAnthropic, filterapi.APISchemaGCPAnthropic, filterapi.APISchemaAWSAnthropic:
			return policyTransportAnthropic
		case filterapi.APISchemaOpenAI:
			// The body was translated to an OpenAI chat completion.
			return policyTransportChat
		}
	case endpointspec.ChatCompletionsBatchEndpointSpec:
		return policyTransportChatBatch
	case endpointspec.PassthroughEndpointSpec:
		return policyTransportNone
	}
	return policyTransportByField
}
