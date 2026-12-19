from google.protobuf import descriptor_pb2 as _descriptor_pb2
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from typing import ClassVar as _ClassVar, Optional as _Optional

DESCRIPTOR: _descriptor.FileDescriptor
FIELD_FIELD_NUMBER: int
field: _descriptor.FieldDescriptor
MESSAGE_FIELD_NUMBER: int
message: _descriptor.FieldDescriptor
VALUE_FIELD_NUMBER: int
value: _descriptor.FieldDescriptor

class ToolFieldOptions(_message.Message):
    __slots__ = ("description", "required")
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    REQUIRED_FIELD_NUMBER: _ClassVar[int]
    description: str
    required: bool
    def __init__(self, description: _Optional[str] = ..., required: _Optional[bool] = ...) -> None: ...

class ToolMessageOptions(_message.Message):
    __slots__ = ("description",)
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    description: str
    def __init__(self, description: _Optional[str] = ...) -> None: ...
