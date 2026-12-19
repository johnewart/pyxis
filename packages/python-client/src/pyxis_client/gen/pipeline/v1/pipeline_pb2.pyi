from ...llmv1 import llm_pb2 as _llm_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import Any as _Any, ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class StepKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STEP_KIND_UNSPECIFIED: _ClassVar[StepKind]
    STEP_KIND_AGENT: _ClassVar[StepKind]
    STEP_KIND_FAN_OUT: _ClassVar[StepKind]
    STEP_KIND_JUDGE: _ClassVar[StepKind]

class RunStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    RUN_STATUS_UNSPECIFIED: _ClassVar[RunStatus]
    RUN_STATUS_PENDING: _ClassVar[RunStatus]
    RUN_STATUS_RUNNING: _ClassVar[RunStatus]
    RUN_STATUS_SUCCEEDED: _ClassVar[RunStatus]
    RUN_STATUS_FAILED: _ClassVar[RunStatus]
    RUN_STATUS_CANCELED: _ClassVar[RunStatus]
STEP_KIND_UNSPECIFIED: StepKind
STEP_KIND_AGENT: StepKind
STEP_KIND_FAN_OUT: StepKind
STEP_KIND_JUDGE: StepKind
RUN_STATUS_UNSPECIFIED: RunStatus
RUN_STATUS_PENDING: RunStatus
RUN_STATUS_RUNNING: RunStatus
RUN_STATUS_SUCCEEDED: RunStatus
RUN_STATUS_FAILED: RunStatus
RUN_STATUS_CANCELED: RunStatus

class PipelineDefinition(_message.Message):
    __slots__ = ("name", "steps")
    NAME_FIELD_NUMBER: _ClassVar[int]
    STEPS_FIELD_NUMBER: _ClassVar[int]
    name: str
    steps: _containers.RepeatedCompositeFieldContainer[PipelineStep]
    def __init__(self, name: _Optional[str] = ..., steps: _Optional[_Iterable[_Union[PipelineStep, _Mapping[_Any, _Any]]]] = ...) -> None: ...

class PipelineStep(_message.Message):
    __slots__ = ("name", "agent_profile", "prompt", "input_schema_json", "output_schema", "retry_limit", "kind", "fan_out", "judge", "story")
    NAME_FIELD_NUMBER: _ClassVar[int]
    AGENT_PROFILE_FIELD_NUMBER: _ClassVar[int]
    PROMPT_FIELD_NUMBER: _ClassVar[int]
    INPUT_SCHEMA_JSON_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_SCHEMA_FIELD_NUMBER: _ClassVar[int]
    RETRY_LIMIT_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    FAN_OUT_FIELD_NUMBER: _ClassVar[int]
    JUDGE_FIELD_NUMBER: _ClassVar[int]
    STORY_FIELD_NUMBER: _ClassVar[int]
    name: str
    agent_profile: str
    prompt: str
    input_schema_json: str
    output_schema: _llm_pb2.ResultSpec
    retry_limit: int
    kind: StepKind
    fan_out: FanOutConfig
    judge: JudgeConfig
    story: str
    def __init__(self, name: _Optional[str] = ..., agent_profile: _Optional[str] = ..., prompt: _Optional[str] = ..., input_schema_json: _Optional[str] = ..., output_schema: _Optional[_Union[_llm_pb2.ResultSpec, _Mapping[_Any, _Any]]] = ..., retry_limit: _Optional[int] = ..., kind: _Optional[_Union[StepKind, str]] = ..., fan_out: _Optional[_Union[FanOutConfig, _Mapping[_Any, _Any]]] = ..., judge: _Optional[_Union[JudgeConfig, _Mapping[_Any, _Any]]] = ..., story: _Optional[str] = ...) -> None: ...

class FanOutConfig(_message.Message):
    __slots__ = ("source_step", "list_field", "max_parallel", "child", "profile_field", "provider_field", "model_field")
    SOURCE_STEP_FIELD_NUMBER: _ClassVar[int]
    LIST_FIELD_FIELD_NUMBER: _ClassVar[int]
    MAX_PARALLEL_FIELD_NUMBER: _ClassVar[int]
    CHILD_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_FIELD_NUMBER: _ClassVar[int]
    PROVIDER_FIELD_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_FIELD_NUMBER: _ClassVar[int]
    source_step: str
    list_field: str
    max_parallel: int
    child: PipelineStep
    profile_field: str
    provider_field: str
    model_field: str
    def __init__(self, source_step: _Optional[str] = ..., list_field: _Optional[str] = ..., max_parallel: _Optional[int] = ..., child: _Optional[_Union[PipelineStep, _Mapping[_Any, _Any]]] = ..., profile_field: _Optional[str] = ..., provider_field: _Optional[str] = ..., model_field: _Optional[str] = ...) -> None: ...

class JudgeConfig(_message.Message):
    __slots__ = ("judge_name", "timeout_ms")
    JUDGE_NAME_FIELD_NUMBER: _ClassVar[int]
    TIMEOUT_MS_FIELD_NUMBER: _ClassVar[int]
    judge_name: str
    timeout_ms: int
    def __init__(self, judge_name: _Optional[str] = ..., timeout_ms: _Optional[int] = ...) -> None: ...

class FanOutProgress(_message.Message):
    __slots__ = ("completed", "total")
    COMPLETED_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    completed: int
    total: int
    def __init__(self, completed: _Optional[int] = ..., total: _Optional[int] = ...) -> None: ...

class StepAttempt(_message.Message):
    __slots__ = ("step_index", "step_name", "attempt", "status", "input_json", "output_json", "failure_reasons", "started_at_unix_ms", "finished_at_unix_ms", "session_id")
    STEP_INDEX_FIELD_NUMBER: _ClassVar[int]
    STEP_NAME_FIELD_NUMBER: _ClassVar[int]
    ATTEMPT_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    INPUT_JSON_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_JSON_FIELD_NUMBER: _ClassVar[int]
    FAILURE_REASONS_FIELD_NUMBER: _ClassVar[int]
    STARTED_AT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    FINISHED_AT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    step_index: int
    step_name: str
    attempt: int
    status: RunStatus
    input_json: str
    output_json: str
    failure_reasons: _containers.RepeatedScalarFieldContainer[str]
    started_at_unix_ms: int
    finished_at_unix_ms: int
    session_id: str
    def __init__(self, step_index: _Optional[int] = ..., step_name: _Optional[str] = ..., attempt: _Optional[int] = ..., status: _Optional[_Union[RunStatus, str]] = ..., input_json: _Optional[str] = ..., output_json: _Optional[str] = ..., failure_reasons: _Optional[_Iterable[str]] = ..., started_at_unix_ms: _Optional[int] = ..., finished_at_unix_ms: _Optional[int] = ..., session_id: _Optional[str] = ...) -> None: ...

class Run(_message.Message):
    __slots__ = ("run_id", "definition", "status", "input_json", "output_json", "failure_reasons", "current_step", "attempts", "created_at_unix_ms", "updated_at_unix_ms", "metadata")
    class MetadataEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    DEFINITION_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    INPUT_JSON_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_JSON_FIELD_NUMBER: _ClassVar[int]
    FAILURE_REASONS_FIELD_NUMBER: _ClassVar[int]
    CURRENT_STEP_FIELD_NUMBER: _ClassVar[int]
    ATTEMPTS_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    UPDATED_AT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    METADATA_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    definition: PipelineDefinition
    status: RunStatus
    input_json: str
    output_json: str
    failure_reasons: _containers.RepeatedScalarFieldContainer[str]
    current_step: int
    attempts: _containers.RepeatedCompositeFieldContainer[StepAttempt]
    created_at_unix_ms: int
    updated_at_unix_ms: int
    metadata: _containers.ScalarMap[str, str]
    def __init__(self, run_id: _Optional[str] = ..., definition: _Optional[_Union[PipelineDefinition, _Mapping[_Any, _Any]]] = ..., status: _Optional[_Union[RunStatus, str]] = ..., input_json: _Optional[str] = ..., output_json: _Optional[str] = ..., failure_reasons: _Optional[_Iterable[str]] = ..., current_step: _Optional[int] = ..., attempts: _Optional[_Iterable[_Union[StepAttempt, _Mapping[_Any, _Any]]]] = ..., created_at_unix_ms: _Optional[int] = ..., updated_at_unix_ms: _Optional[int] = ..., metadata: _Optional[_Mapping[str, str]] = ...) -> None: ...

class StartRunRequest(_message.Message):
    __slots__ = ("definition", "input_json", "metadata")
    class MetadataEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    DEFINITION_FIELD_NUMBER: _ClassVar[int]
    INPUT_JSON_FIELD_NUMBER: _ClassVar[int]
    METADATA_FIELD_NUMBER: _ClassVar[int]
    definition: PipelineDefinition
    input_json: str
    metadata: _containers.ScalarMap[str, str]
    def __init__(self, definition: _Optional[_Union[PipelineDefinition, _Mapping[_Any, _Any]]] = ..., input_json: _Optional[str] = ..., metadata: _Optional[_Mapping[str, str]] = ...) -> None: ...

class StartRunResponse(_message.Message):
    __slots__ = ("run",)
    RUN_FIELD_NUMBER: _ClassVar[int]
    run: Run
    def __init__(self, run: _Optional[_Union[Run, _Mapping[_Any, _Any]]] = ...) -> None: ...

class GetRunRequest(_message.Message):
    __slots__ = ("run_id",)
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    def __init__(self, run_id: _Optional[str] = ...) -> None: ...

class GetRunResponse(_message.Message):
    __slots__ = ("run",)
    RUN_FIELD_NUMBER: _ClassVar[int]
    run: Run
    def __init__(self, run: _Optional[_Union[Run, _Mapping[_Any, _Any]]] = ...) -> None: ...

class ListRunsRequest(_message.Message):
    __slots__ = ("status", "page_size", "page_token")
    STATUS_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    status: RunStatus
    page_size: int
    page_token: str
    def __init__(self, status: _Optional[_Union[RunStatus, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListRunsResponse(_message.Message):
    __slots__ = ("runs", "next_page_token")
    RUNS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    runs: _containers.RepeatedCompositeFieldContainer[Run]
    next_page_token: str
    def __init__(self, runs: _Optional[_Iterable[_Union[Run, _Mapping[_Any, _Any]]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class CancelRunRequest(_message.Message):
    __slots__ = ("run_id", "reason")
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    reason: str
    def __init__(self, run_id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class CancelRunResponse(_message.Message):
    __slots__ = ("run",)
    RUN_FIELD_NUMBER: _ClassVar[int]
    run: Run
    def __init__(self, run: _Optional[_Union[Run, _Mapping[_Any, _Any]]] = ...) -> None: ...

class WatchRunRequest(_message.Message):
    __slots__ = ("run_id", "after_seq")
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    AFTER_SEQ_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    after_seq: int
    def __init__(self, run_id: _Optional[str] = ..., after_seq: _Optional[int] = ...) -> None: ...

class RunEvent(_message.Message):
    __slots__ = ("run_id", "run_status", "attempt", "snapshot", "at_unix_ms", "fan_out_progress", "seq")
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_STATUS_FIELD_NUMBER: _ClassVar[int]
    ATTEMPT_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    AT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    FAN_OUT_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    run_id: str
    run_status: RunStatus
    attempt: StepAttempt
    snapshot: Run
    at_unix_ms: int
    fan_out_progress: FanOutProgress
    seq: int
    def __init__(self, run_id: _Optional[str] = ..., run_status: _Optional[_Union[RunStatus, str]] = ..., attempt: _Optional[_Union[StepAttempt, _Mapping[_Any, _Any]]] = ..., snapshot: _Optional[_Union[Run, _Mapping[_Any, _Any]]] = ..., at_unix_ms: _Optional[int] = ..., fan_out_progress: _Optional[_Union[FanOutProgress, _Mapping[_Any, _Any]]] = ..., seq: _Optional[int] = ...) -> None: ...
