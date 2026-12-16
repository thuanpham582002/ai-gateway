// Copyright Envoy AI Gateway Authors
// SPDX-License-Identifier: Apache-2.0
// The full text of the Apache license is available in the LICENSE file at
// the root of the repo.

package extensionserver

import (
	"context"

	egextension "github.com/envoyproxy/gateway/proto/extension"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
	gwaiev1 "sigs.k8s.io/gateway-api-inference-extension/api/v1"
)

// PostRouteModify allows an extension to modify routes after they are generated.
func (s *Server) PostRouteModify(_ context.Context, req *egextension.PostRouteModifyRequest) (*egextension.PostRouteModifyResponse, error) {
	if req.Route == nil {
		return nil, nil
	}

	// Check if we have backend extension resources (InferencePool resources).
	if req.PostRouteContext == nil || len(req.PostRouteContext.ExtensionResources) == 0 {
		// No backend extension resources, skip.
		return &egextension.PostRouteModifyResponse{Route: req.Route}, nil
	}

	// Parse InferencePool resources from BackendExtensionResources.
	inferencePools := s.constructInferencePoolsFrom(req.PostRouteContext.ExtensionResources)

	// If we found InferencePool(s), configure the route with the ext_proc per-route config.
	// InferencePool configuration only applies to forwarding routes (RouteAction).
	// Non-forwarding routes (e.g. DirectResponse, Redirect) cannot route to an InferencePool.
	if len(inferencePools) > 0 {
		routeAction := req.Route.GetRoute()
		if routeAction == nil {
			first := inferencePools[0]
			return nil, status.Errorf(codes.FailedPrecondition, "cannot configure InferencePool %s/%s on non-forwarding route %q", first.Namespace, first.Name, req.Route.Name)
		}

		// A route may reference multiple (weighted) InferencePools. Only pools with an
		// endpoint picker get EPP wiring: spec.endpointPickerRef is optional as of Gateway API
		// Inference Extension v1.5.0 and we don't yet support routing traffic without one, so
		// pools lacking it are left as Envoy Gateway generated them rather than wiring up EPP
		// config that would panic on the nil reference.
		eppPools := make([]*gwaiev1.InferencePool, 0, len(inferencePools))
		for _, pool := range inferencePools {
			if pool.Spec.EndpointPickerRef != nil {
				eppPools = append(eppPools, pool)
			}
		}
		if len(eppPools) == 0 {
			return &egextension.PostRouteModifyResponse{Route: req.Route}, nil
		}

		// Disable auto host rewrite to prevent Envoy from overriding the host header
		// set by the endpoint picker. The endpoint picker sets the destination via
		// x-gateway-destination-endpoint header and we need to preserve the original
		// host for proper routing to the selected endpoint.
		routeAction.HostRewriteSpecifier = &routev3.RouteAction_AutoHostRewrite{
			AutoHostRewrite: wrapperspb.Bool(false),
		}
		if req.Route.TypedPerFilterConfig == nil {
			req.Route.TypedPerFilterConfig = make(map[string]*anypb.Any)
		}
		for _, pool := range eppPools {
			buildEPPMetadataForRoute(req.Route, pool)
		}
	}

	return &egextension.PostRouteModifyResponse{Route: req.Route}, nil
}
