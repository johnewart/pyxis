/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 *
 * Client for llmd's PipelineService (sequential agent pipelines with stored
 * runs). Transport-agnostic, like every other wrapper in this package. Scope is
 * sent as gRPC metadata (llmd-tenant-id / llmd-scope-id) on every call.
 */

import { createClient, type Client, type Transport } from "@connectrpc/connect";

import { PipelineService } from "./gen/pipeline/v1/pipeline_pb.js";
import { scopeHeaders, type ScopeIdentity } from "./transport.js";

export type PipelineServiceClient = Client<typeof PipelineService>;

/** Builds a PipelineService client over any Connect transport. */
export function createPipelineClient(transport: Transport): PipelineServiceClient {
  return createClient(PipelineService, transport);
}

/** Call options that carry the tenant/scope metadata PipelineService requires. */
export function pipelineCallOptions(scope: ScopeIdentity): { headers: Headers } {
  return { headers: scopeHeaders(scope) };
}
