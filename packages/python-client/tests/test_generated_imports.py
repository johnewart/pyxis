"""Every generated protobuf/gRPC module imports as part of pyxis_client.gen.

Regression: policy_pb2 (and its stub and gRPC module) imported its
dependency as a top-level module (``from llmv1 import llm_pb2``), so importing
it failed; and pipeline.proto was never generated. ``make generate-python``
now rewrites those imports and generates every proto.
"""

import importlib
import pathlib

import pytest

GEN = pathlib.Path(__file__).resolve().parent.parent / "src" / "pyxis_client" / "gen"

MODULES = sorted(
    ".".join(("pyxis_client", "gen") + p.relative_to(GEN).with_suffix("").parts)
    for p in GEN.rglob("*_pb2*.py")
)


def test_every_proto_is_generated():
    for name in ("llm_pb2", "policy_pb2", "pipeline_pb2", "knowledge_pb2", "mcpproxy_pb2", "llamacpp_pb2"):
        assert any(m.endswith("." + name) for m in MODULES), f"{name} is not generated"


@pytest.mark.parametrize("module", MODULES)
def test_generated_module_imports(module):
    importlib.import_module(module)


def test_hook_request_has_scope_and_story():
    from pyxis_client.gen.llmv1 import llm_pb2

    req = llm_pb2.HookRequest(scope=llm_pb2.HookScope(tenant_id="t", scope_id="s"), story="st")
    assert req.scope.scope_id == "s" and req.story == "st"
