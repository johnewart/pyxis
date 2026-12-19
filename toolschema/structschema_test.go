package toolschema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type inner struct {
	Name string `json:"name" tool:"required"`
}

type sample struct {
	Path    string         `json:"path" tool:"required" desc:"File path"`
	Mode    string         `json:"mode,omitempty" enum:"fast,slow"`
	Count   int32          `json:"count,omitempty"`
	Inner   inner          `json:"inner_thing"`
	Ptr     *inner         `json:"ptr,omitempty"`
	List    []inner        `json:"list_items"`
	Tags    []string       `json:"tags"`
	Extra   map[string]any `json:"extra"`
	Any     any            `json:"anything"`
	Skipped string         `json:"-"`
}

type recursive struct {
	Next *recursive `json:"next"`
}

func TestForStructRules(t *testing.T) {
	s, err := ForStruct(reflect.TypeOf(sample{}))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckObjectSchema(s); err != nil {
		t.Fatalf("CheckObjectSchema: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	if m["additionalProperties"] != false {
		t.Errorf("additionalProperties = %v", m["additionalProperties"])
	}
	if req, _ := json.Marshal(m["required"]); string(req) != `["path"]` {
		t.Errorf("required = %s", req)
	}
	props := m["properties"].(map[string]any)
	if _, ok := props["Skipped"]; ok || len(props) != 9 {
		t.Errorf("properties = %v", props)
	}
	mode, _ := json.Marshal(props["mode"])
	if string(mode) != `{"enum":["fast","slow"],"type":"string"}` {
		t.Errorf("mode = %s", mode)
	}
	path, _ := json.Marshal(props["path"])
	if string(path) != `{"description":"File path","type":"string"}` {
		t.Errorf("path = %s", path)
	}
	inn := props["inner_thing"].(map[string]any)
	if inn["additionalProperties"] != false || inn["type"] != "object" {
		t.Errorf("inner = %v", inn)
	}
	list := props["list_items"].(map[string]any)
	if list["type"] != "array" || list["items"].(map[string]any)["type"] != "object" {
		t.Errorf("list = %v", list)
	}
	extra, _ := json.Marshal(props["extra"])
	if string(extra) != `{"type":"object"}` {
		t.Errorf("extra = %s", extra)
	}
	free, _ := json.Marshal(props["anything"])
	if string(free) != `{}` {
		t.Errorf("anything = %s", free)
	}
}

func TestForStructRefusesRecursion(t *testing.T) {
	_, err := ForStruct(reflect.TypeOf(recursive{}))
	if err == nil || !strings.Contains(err.Error(), "recursive") {
		t.Fatalf("err = %v", err)
	}
}

func TestForTypeMatchesForStruct(t *testing.T) {
	a, err := ForType[inner]()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ForStruct(reflect.TypeOf(inner{}))
	if a != b {
		t.Errorf("%s != %s", a, b)
	}
}
