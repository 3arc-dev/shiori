package wire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The existing domain and view models use encoding/json. Only the generated
// message crosses the connection. Preserve integers through both conversions,
// especially draft generations, and keep absent lists separate from empty ones.
func Encode(value any, msg proto.Message) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data, err := convert(raw, msg, true)
	if err != nil {
		return err
	}
	return protojson.Unmarshal(data, msg)
}

func ModelJSON(msg proto.Message) (json.RawMessage, error) {
	raw, err := (protojson.MarshalOptions{EmitDefaultValues: true}).Marshal(msg)
	if err != nil {
		return nil, err
	}
	return convert(raw, msg, false)
}

func convert(raw []byte, msg proto.Message, toWire bool) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	desc := msg.ProtoReflect().Descriptor()
	if v == nil {
		// A top-level collection response has no separate presence bit.
		if f := desc.Fields().ByName("items"); f != nil && f.IsList() {
			v = []any{}
		} else {
			v = map[string]any{}
		}
	}
	out, err := convertObject(desc, v, toWire)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// Collection wrappers are the only messages with a single "items" field.
// An active oneof represents a polymorphic display value, not a new UI object.
func convertObject(desc protoreflect.MessageDescriptor, v any, toWire bool) (any, error) {
	if v == nil {
		return nil, nil
	}
	fields := desc.Fields()
	wrapper := ""
	if fields.Len() == 1 && (fields.Get(0).Name() == "items" || desc.Name() == "NotifySubsessionQueueRequest") {
		wrapper = fields.Get(0).JSONName()
		if toWire {
			v = map[string]any{wrapper: v}
		}
	}
	choice := desc.Oneofs().ByName("value")
	if choice != nil && toWire {
		key := "text"
		switch v.(type) {
		case map[string]any:
			key = "fields"
			if desc.Name() == "FileChangeKind" {
				key = "object"
			}
		case []any:
			key = "changes"
		case bool:
			key = "flag"
		case json.Number:
			key = "number"
		}
		v = map[string]any{key: v}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected object for %s", desc.Name())
	}
	var extra map[string]any
	var nulls, empty []string
	local := fields.ByName("local_presence") != nil
	for key, item := range obj {
		f := fields.ByJSONName(key)
		if fields.ByName("extra_json") != nil && toWire && (f == nil || f.Name() == "extra_json" || f.Name() == "local_presence") {
			if extra == nil {
				extra = map[string]any{}
			}
			extra[key] = item
			delete(obj, key)
			continue
		}
		if f == nil {
			return nil, fmt.Errorf("unknown field %s.%s", desc.Name(), key)
		}
		if item == nil && toWire && (strings.HasPrefix(string(desc.Name()), "Judge") || f.Message() != nil && f.Message().Name() == "JudgeSettings") {
			return nil, fmt.Errorf("null is not allowed for %s.%s", desc.Name(), key)
		}
		if local && toWire {
			if item == nil && f.Kind() != protoreflect.BytesKind {
				nulls = append(nulls, key)
			} else if list, ok := item.([]any); ok && len(list) == 0 && f.IsList() {
				empty = append(empty, key)
			}
		}
		converted, err := convertField(f, item, toWire)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", desc.Name(), key, err)
		}
		obj[key] = converted
	}
	if local {
		draft, _ := obj["draft"].(map[string]any)
		if toWire {
			effort, present := draft["effort"]
			if len(nulls)+len(empty) > 0 || present && effort == nil {
				slices.Sort(nulls)
				slices.Sort(empty)
				obj["localPresence"] = map[string]any{"nullFields": nulls, "emptyLists": empty, "draftEffortNull": present && effort == nil}
			}
		} else {
			hints, _ := obj["localPresence"].(map[string]any)
			delete(obj, "localPresence")
			// ProtoJSON emits all repeated fields, even if the provider omitted them.
			lists, _ := hints["emptyLists"].([]any)
			for k, value := range obj {
				if list, ok := value.([]any); ok && len(list) == 0 && !slices.Contains(lists, any(k)) {
					delete(obj, k)
				}
			}
			names, _ := hints["nullFields"].([]any)
			for _, name := range names {
				if key, ok := name.(string); ok && fields.ByJSONName(key) != nil && key != "localPresence" {
					if _, exists := obj[key]; !exists {
						obj[key] = nil
					}
				}
			}
			if draft != nil && hints["draftEffortNull"] == true && draft["effort"] == nil {
				draft["effort"] = nil
			}
		}
	}
	if extra != nil {
		encoded, err := json.Marshal(extra)
		if err != nil {
			return nil, err
		}
		obj["extraJson"] = encoded
	}
	if !toWire {
		if fields.ByName("extra_json") != nil {
			if payload, ok := obj["extraJson"].(json.RawMessage); ok {
				delete(obj, "extraJson")
				var provider map[string]json.RawMessage
				if err := json.Unmarshal(payload, &provider); err != nil {
					return nil, err
				}
				for k, v := range provider {
					if f := fields.ByJSONName(k); f != nil && f.Name() != "extra_json" && f.Name() != "local_presence" {
						return nil, errors.New("provider field shadows a typed event field")
					}
					obj[k] = v
				}
			}
		}
		if wrapper != "" {
			return obj[wrapper], nil
		}
		if choice != nil {
			for _, item := range obj {
				return item, nil
			}
			return nil, errors.New("missing projected value")
		}
	}
	return obj, nil
}

func convertField(f protoreflect.FieldDescriptor, v any, toWire bool) (any, error) {
	if f.IsMap() {
		if m, ok := v.(map[string]any); ok {
			for key, val := range m {
				item, err := convertValue(f.MapValue(), val, toWire)
				if err != nil {
					return nil, err
				}
				m[key] = item
			}
		}
		return v, nil
	}
	if f.IsList() {
		if list, ok := v.([]any); ok {
			for i, val := range list {
				item, err := convertValue(f, val, toWire)
				if err != nil {
					return nil, err
				}
				list[i] = item
			}
		}
		return v, nil
	}
	return convertValue(f, v, toWire)
}

func convertValue(f protoreflect.FieldDescriptor, v any, toWire bool) (any, error) {
	switch f.Kind() {
	case protoreflect.MessageKind:
		return convertObject(f.Message(), v, toWire)
	case protoreflect.Int64Kind, protoreflect.Uint64Kind:
		if !toWire {
			if text, ok := v.(string); ok {
				return json.Number(text), nil
			}
		}
	case protoreflect.BytesKind:
		if !strings.HasSuffix(string(f.Name()), "_json") {
			break
		}
		if toWire {
			b, err := json.Marshal(v)
			return b, err
		}
		text, ok := v.(string)
		if !ok {
			return nil, errors.New("invalid JSON field")
		}
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil || !json.Valid(b) {
			return nil, errors.New("invalid JSON field")
		}
		return json.RawMessage(b), nil
	}
	return v, nil
}
