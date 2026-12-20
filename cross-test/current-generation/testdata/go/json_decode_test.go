// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the shared JSON decoding fixture (AP-21, tacplus#1295).
// NOT generated: run.sh copies this file and json_decode_cases.json into the
// generated common2/user package before `go test ./...`.
//
// What it pins: DecodeProbeFromJSON accepts and refuses every input of
// json_decode_cases.json as Java's and Rust's generated decoders do. It
// skipped an enum it could not parse and a message that failed to decode, so
// the rest came back as if whole. ToJSON writes the zero value as its proto
// name and an undeclared value as its number, never the "" placeholder.
// Numbers are compared as their JSON text (json.Number), so a uint64 near
// 2^64 is compared exactly, not through a float64.

package user

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
)

type jsonDecodeCase struct {
	Name string          `json:"name"`
	JSON json.RawMessage `json:"json"`
	Text *string         `json:"text"`
	Want map[string]any  `json:"want"`
}

// input is the case's input: its raw text when it has one (a spelling the
// case file's own JSON cannot keep, such as a duplicate key), else its json.
func (c jsonDecodeCase) input() []byte {
	if c.Text != nil {
		return []byte(*c.Text)
	}
	return c.JSON
}

// decodeNumbers reads data with each number kept as its text.
func decodeNumbers(t *testing.T, data []byte, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		t.Fatal(err)
	}
}

// jsonFloat is a float as the view states it: a number, or for NaN and the
// infinities the string proto3 JSON writes. A float32 is widened exactly.
func jsonFloat(f float64) any {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return f
}

// byteList is bytes as the view states them: a list of numbers.
func byteList(b []byte) []any {
	s := []any{}
	for _, v := range b {
		s = append(s, int(v))
	}
	return s
}

// decodeProbeView is the language-neutral view json_decode_cases.json states.
func decodeProbeView(t *testing.T, p *DecodeProbe) map[string]any {
	t.Helper()
	view := map[string]any{}
	if p.Shade != 0 {
		view["shade"] = int(p.Shade)
	}
	if len(p.Shades) > 0 {
		var s []any
		for _, v := range p.Shades {
			s = append(s, int(v))
		}
		view["shades"] = s
	}
	if p.Tag != nil {
		view["tag"] = int(p.Tag.Shade)
	}
	if len(p.Tags) > 0 {
		var s []any
		for _, v := range p.Tags {
			s = append(s, int(v.Shade))
		}
		view["tags"] = s
	}
	if len(p.TagMap) > 0 {
		m := map[string]any{}
		for k, v := range p.TagMap {
			m[k] = int(v.Shade)
		}
		view["tag_map"] = m
	}
	if pick, ok := p.Pick.(*DecodeProbe_PickedTag); ok {
		view["picked_tag"] = int(pick.PickedTag.Shade)
	}
	if pick, ok := p.Pick.(*DecodeProbe_PickedCount); ok {
		view["picked_count"] = pick.PickedCount
	}
	if pick, ok := p.Pick.(*DecodeProbe_PickedOn); ok {
		view["picked_on"] = pick.PickedOn
	}
	if len(p.Labels) > 0 {
		view["labels"] = p.Labels
	}
	if len(p.Counts) > 0 {
		m := map[string]any{}
		for k, v := range p.Counts {
			m[strconv.Itoa(int(k))] = int(v)
		}
		view["counts"] = m
	}
	if p.Count != 0 {
		view["count"] = p.Count
	}
	if len(p.ShadeMap) > 0 {
		m := map[string]any{}
		for k, v := range p.ShadeMap {
			m[k] = int(v)
		}
		view["shade_map"] = m
	}
	if p.Note != "" {
		view["note"] = p.Note
	}
	if p.Size != 0 {
		view["size"] = p.Size
	}
	if p.Big != 0 {
		view["big"] = p.Big
	}
	if p.On {
		view["on"] = true
	}
	if len(p.Blob) > 0 {
		view["blob"] = byteList(p.Blob)
	}
	if p.Ratio != 0 {
		view["ratio"] = jsonFloat(float64(p.Ratio))
	}
	if p.Maybe != nil {
		view["maybe"] = *p.Maybe
	}
	if len(p.ShadeByFlag) > 0 {
		m := map[string]any{}
		for k, v := range p.ShadeByFlag {
			m[strconv.FormatBool(k)] = int(v)
		}
		view["shade_by_flag"] = m
	}
	if p.Weight != 0 {
		view["weight"] = jsonFloat(p.Weight)
	}
	scalars := map[string]any{"small": p.Small, "zig32": p.Zig32, "zig64": p.Zig64, "fix32": p.Fix32, "fix64": p.Fix64, "sfix32": p.Sfix32, "sfix64": p.Sfix64}
	for k, v := range scalars {
		if !reflect.ValueOf(v).IsZero() {
			view[k] = v
		}
	}
	lists := map[string]any{"rep_int32": p.RepInt32, "rep_int64": p.RepInt64, "rep_uint32": p.RepUint32, "rep_uint64": p.RepUint64, "rep_bool": p.RepBool}
	for k, v := range lists {
		if reflect.ValueOf(v).Len() > 0 {
			view[k] = v
		}
	}
	if len(p.RepFloat) > 0 {
		var s []any
		for _, v := range p.RepFloat {
			s = append(s, jsonFloat(float64(v)))
		}
		view["rep_float"] = s
	}
	if len(p.RepDouble) > 0 {
		var s []any
		for _, v := range p.RepDouble {
			s = append(s, jsonFloat(v))
		}
		view["rep_double"] = s
	}
	if len(p.RepBytes) > 0 {
		var s []any
		for _, v := range p.RepBytes {
			s = append(s, byteList(v))
		}
		view["rep_bytes"] = s
	}
	keyed := func(name string, m any, value func(any) any) {
		rv := reflect.ValueOf(m)
		if rv.Len() == 0 {
			return
		}
		out := map[string]any{}
		for _, k := range rv.MapKeys() {
			out[fmt.Sprint(k.Interface())] = value(rv.MapIndex(k).Interface())
		}
		view[name] = out
	}
	same := func(v any) any { return v }
	keyed("by_int64", p.ByInt64, same)
	keyed("by_uint32", p.ByUint32, same)
	keyed("by_uint64", p.ByUint64, func(v any) any { return jsonFloat(v.(float64)) })
	keyed("by_bool", p.ByBool, same)
	keyed("by_fix32", p.ByFix32, same)
	keyed("by_fix64", p.ByFix64, same)
	keyed("by_zig32", p.ByZig32, func(v any) any { return jsonFloat(float64(v.(float32))) })
	keyed("by_name", p.ByName, func(v any) any { return byteList(v.([]byte)) })
	keyed("notes", p.Notes, same)
	if p.KeyedNote != "" {
		view["keyed_note"] = p.KeyedNote
	}
	if p.AliasNote != "" {
		view["alias_note"] = p.AliasNote
	}
	if p.MaybeNote != nil {
		view["maybe_note"] = *p.MaybeNote
	}
	if p.MaybeOn != nil {
		view["maybe_on"] = *p.MaybeOn
	}
	if p.MaybeWeight != nil {
		view["maybe_weight"] = jsonFloat(*p.MaybeWeight)
	}
	if p.MaybeShade != nil {
		view["maybe_shade"] = int(*p.MaybeShade)
	}
	if pick, ok := p.Pick.(*DecodeProbe_PickedNote); ok {
		view["picked_note"] = pick.PickedNote
	}
	if pick, ok := p.Pick.(*DecodeProbe_PickedWeight); ok {
		view["picked_weight"] = jsonFloat(pick.PickedWeight)
	}
	if pick, ok := p.Pick.(*DecodeProbe_PickedBlob); ok {
		view["picked_blob"] = byteList(pick.PickedBlob)
	}
	if p.At != nil {
		view["at"] = []any{p.At.Seconds, p.At.Nanos}
	}
	if p.Span != nil {
		view["span"] = []any{p.Span.Seconds, p.Span.Nanos}
	}
	if p.Limit != nil {
		view["limit"] = p.Limit.Value
	}
	if p.AliasCount != 0 {
		view["alias_count"] = p.AliasCount
	}
	if p.AliasRatio != 0 {
		view["alias_ratio"] = jsonFloat(float64(p.AliasRatio))
	}
	if p.AliasKeyed != nil {
		k := map[string]any{}
		if len(p.AliasKeyed.ById) > 0 {
			m := map[string]any{}
			for id, v := range p.AliasKeyed.ById {
				m[strconv.FormatInt(id, 10)] = v
			}
			k["by_id"] = m
		}
		if p.AliasKeyed.N != 0 {
			k["n"] = p.AliasKeyed.N
		}
		if len(p.AliasKeyed.Data) > 0 {
			k["data"] = byteList(p.AliasKeyed.Data)
		}
		view["alias_keyed"] = k
	}
	if p.FlagValue != nil {
		view["flag_value"] = p.FlagValue.Value
	}
	if p.TextValue != nil {
		view["text_value"] = p.TextValue.Value
	}
	if p.AmountValue != nil {
		view["amount_value"] = jsonFloat(p.AmountValue.Value)
	}
	if p.FractionValue != nil {
		view["fraction_value"] = jsonFloat(float64(p.FractionValue.Value))
	}
	if p.Extra != nil {
		b, err := protojson.Marshal(p.Extra)
		if err != nil {
			t.Fatal(err)
		}
		view["extra"] = json.RawMessage(b)
	}
	// Compare through JSON, each number as its text.
	b, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	decodeNumbers(t, b, &out)
	return out
}

func TestDecodeProbeSharedJSONCases(t *testing.T) {
	data, err := os.ReadFile("json_decode_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Accept []jsonDecodeCase `json:"accept"`
		Reject []jsonDecodeCase `json:"reject"`
	}
	decodeNumbers(t, data, &cases)
	if len(cases.Accept) == 0 || len(cases.Reject) == 0 {
		t.Fatal("json_decode_cases.json holds no cases")
	}
	for _, c := range cases.Accept {
		got, err := DecodeProbeFromJSON(c.input())
		if err != nil {
			t.Errorf("accept %q: %s failed: %v", c.Name, c.input(), err)
			continue
		}
		if view := decodeProbeView(t, got); !reflect.DeepEqual(view, c.Want) {
			t.Errorf("accept %q: %s gave %v, want %v", c.Name, c.input(), view, c.Want)
		}
	}
	for _, c := range cases.Reject {
		// A panic is a failure, not a refusal: the read must return an error.
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("reject %q: %s panicked: %v", c.Name, c.input(), r)
				}
			}()
			if got, err := DecodeProbeFromJSON(c.input()); err == nil {
				t.Errorf("reject %q: %s was read as %v", c.Name, c.input(), decodeProbeView(t, got))
			}
		}()
	}
}

// A quoted integer of a million digits is refused, and quickly: Java parsed
// one with BigDecimal, whose cost grows with the square of its length. The
// bound is loose; a linear read takes milliseconds.
func TestDecodeProbeFromJSONRefusesALongDigitStringQuickly(t *testing.T) {
	digits := "1" + strings.Repeat("0", 999999)
	for _, field := range []string{"count", "size", "big", "small", "limit", "alias_count"} {
		start := time.Now()
		if got, err := DecodeProbeFromJSON([]byte(`{"` + field + `":"` + digits + `"}`)); err == nil {
			t.Errorf("%s: a million-digit integer was read as %v", field, decodeProbeView(t, got))
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: refusing a million-digit integer took %v", field, d)
		}
	}
	// A float's text is read in time linear in its length too.
	for _, field := range []string{"ratio", "weight", "amount_value", "fraction_value"} {
		start := time.Now()
		if _, err := DecodeProbeFromJSON([]byte(`{"` + field + `":"0.` + digits + `"}`)); err != nil {
			t.Errorf("%s: a million-digit fraction failed: %v", field, err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: reading a million-digit fraction took %v", field, d)
		}
	}
	start := time.Now()
	if _, err := DecodeProbeFromJSON([]byte(`{"by_int64":{"` + digits + `":"a"}}`)); err == nil {
		t.Errorf("by_int64: a million-digit key was read")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("by_int64: refusing a million-digit key took %v", d)
	}
}

// NaN and the infinities read in a FloatValue and a DoubleValue, as protojson
// reads and writes them. Rust refuses them, a documented deviation its own
// test pins: prost holds these wrappers as a bare float that pbjson reads
// from a JSON number only.
func TestDecodeProbeFromJSONReadsNaNInFloatWrappers(t *testing.T) {
	got, err := DecodeProbeFromJSON([]byte(`{"amount_value":"NaN","fraction_value":"-Infinity"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !math.IsNaN(got.AmountValue.GetValue()) || !math.IsInf(float64(got.FractionValue.GetValue()), -1) {
		t.Errorf("got amount_value %v, fraction_value %v", got.AmountValue, got.FractionValue)
	}
}

// A float32 written as a JSON number whose nearest double is a float32
// midpoint, but which is itself above it, rounds up to the next float32, as
// its string form does in all three languages (json_decode_cases.json). Rust
// reads a JSON number through a double and rounds twice, to 1: a documented
// deviation (docs/USER.md) its own test pins.
func TestDecodeProbeFromJSONRoundsAFloat32NumberOnce(t *testing.T) {
	got, err := DecodeProbeFromJSON([]byte(`{"ratio":1.00000005960464477539062500000000001}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := float32(1.0000001192092896); got.Ratio != want {
		t.Errorf("ratio = %v, want %v", got.Ratio, want)
	}
	got, err = DecodeProbeFromJSON([]byte(`{"fraction_value":1.00000005960464477539062500000000001}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := float32(1.0000001192092896); got.FractionValue.GetValue() != want {
		t.Errorf("fraction_value = %v, want %v", got.FractionValue, want)
	}
}

// Bytes that are not UTF-8 fail, as Rust's reader fails them (Java reads a
// String, so it never sees them); encoding/json reads them as U+FFFD.
func TestDecodeProbeFromJSONRefusesInvalidUTF8(t *testing.T) {
	if got, err := DecodeProbeFromJSON([]byte("{\"note\": \"\xff\"}")); err == nil {
		t.Errorf("invalid UTF-8 was read as %v", decodeProbeView(t, got))
	}
}

func TestDecodeProbeToJSONWritesNamesAndNumbersNotPlaceholders(t *testing.T) {
	msg := &DecodeProbe{
		Shade:       DecodeShade_DECODE_SHADE_DARK,
		Shades:      []DecodeShade{DecodeShade_DECODE_SHADE_UNDEFINED, DecodeShade_DECODE_SHADE_DARK},
		Tag:         &DecodeTag{},
		Tags:        []*DecodeTag{{}, {Shade: DecodeShade_DECODE_SHADE_LIGHT}},
		TagMap:      map[string]*DecodeTag{"a": {}},
		Pick:        &DecodeProbe_PickedTag{PickedTag: &DecodeTag{Shade: DecodeShade_DECODE_SHADE_LIGHT}},
		ShadeMap:    map[string]DecodeShade{"z": DecodeShade_DECODE_SHADE_UNDEFINED, "d": DecodeShade_DECODE_SHADE_DARK},
		Size:        4294967295,
		Big:         18446744073709551615,
		On:          true,
		Blob:        []byte("hi"),
		Ratio:       -0.25,
		Maybe:       new(int64),
		ShadeByFlag: map[bool]DecodeShade{true: DecodeShade_DECODE_SHADE_DARK, false: DecodeShade_DECODE_SHADE_UNDEFINED},
		ByUint32:    map[uint32]bool{4294967295: true},
		ByUint64:    map[uint64]float64{18446744073709551615: 0.5},
		ByFix32:     map[uint32]int64{4294967295: 7},
		ByFix64:     map[uint64]uint64{18446744073709551615: 18446744073709551615},
	}
	out, err := DecodeProbeToJSON(msg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"shades":["DECODE_SHADE_UNDEFINED","dark"]`) {
		t.Errorf("ToJSON did not write the zero value as its proto name beside a name: %s", out)
	}
	back, err := DecodeProbeFromJSON(out)
	if err != nil {
		t.Fatalf("FromJSON of ToJSON's own %s failed: %v", out, err)
	}
	var want map[string]any
	decodeNumbers(t, []byte(`{"shade": 2, "shades": [0, 2], "tag": 0, "tags": [0, 1], "tag_map": {"a": 0}, "picked_tag": 1,
		"shade_map": {"z": 0, "d": 2}, "size": 4294967295, "big": 18446744073709551615, "on": true, "blob": [104, 105],
		"ratio": -0.25, "maybe": 0, "shade_by_flag": {"true": 2, "false": 0},
		"by_uint32": {"4294967295": true}, "by_uint64": {"18446744073709551615": 0.5},
		"by_fix32": {"4294967295": 7}, "by_fix64": {"18446744073709551615": 18446744073709551615}}`), &want)
	if view := decodeProbeView(t, back); !reflect.DeepEqual(view, want) {
		t.Errorf("ToJSON -> FromJSON gave %v, want %v (via %s)", view, want, out)
	}

	// A value this schema does not declare is written as its number, so it
	// survives a reader that knows it; this schema's reader refuses it.
	unknown, err := DecodeProbeToJSON(&DecodeProbe{Shade: DecodeShade(7), Shades: []DecodeShade{7}, ShadeMap: map[string]DecodeShade{"u": 7}})
	if err != nil {
		t.Fatal(err)
	}
	if string(unknown) != `{"shade":7,"shades":[7],"shade_map":{"u":7}}` {
		t.Errorf("ToJSON of an undeclared value: %s, want its number", unknown)
	}
	if _, err := DecodeProbeFromJSON(unknown); err == nil {
		t.Errorf("FromJSON read the undeclared value of %s", unknown)
	}

	// A oneof scalar is written only when it is the member set, so it never
	// displaces the member that is; and at zero when it is.
	counted, err := DecodeProbeToJSON(&DecodeProbe{Pick: &DecodeProbe_PickedCount{PickedCount: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if string(counted) != `{"picked_count":0}` {
		t.Errorf("ToJSON of a oneof scalar at zero: %s", counted)
	}
	back, err = DecodeProbeFromJSON(counted)
	if err != nil {
		t.Fatalf("FromJSON of ToJSON's own %s failed: %v", counted, err)
	}
	if _, ok := back.Pick.(*DecodeProbe_PickedCount); !ok {
		t.Errorf("ToJSON -> FromJSON of %s lost the oneof scalar: %v", counted, back.Pick)
	}
}

// The YAML and TOML writers go through ToJSON's bytes and the readers through
// FromJSON, so an enum is a name there too, never the helper struct's raw
// bytes (a json.RawMessage marshalled by YAML or TOML is a list of numbers).
func TestDecodeProbeYAMLAndTOMLWriteEnumsAsNames(t *testing.T) {
	msg := &DecodeProbe{Shade: DecodeShade_DECODE_SHADE_DARK, Shades: []DecodeShade{DecodeShade_DECODE_SHADE_LIGHT},
		ShadeMap: map[string]DecodeShade{"a": DecodeShade_DECODE_SHADE_DARK}, Count: 5}
	y, err := DecodeProbeToYAML(msg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(y), "shade: dark") || !strings.Contains(string(y), "- light") || !strings.Contains(string(y), "a: dark") {
		t.Errorf("ToYAML did not write enums as names:\n%s", y)
	}
	tm, err := DecodeProbeToTOML(msg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tm), "shade = 'dark'") || !strings.Contains(string(tm), "shades = ['light']") {
		t.Errorf("ToTOML did not write enums as names:\n%s", tm)
	}
	for _, data := range [][]byte{y, tm} {
		back, err := DecodeProbeFromBytes(data)
		if err != nil {
			t.Fatalf("FromBytes of %s failed: %v", data, err)
		}
		if back.Shade != msg.Shade || len(back.Shades) != 1 || back.Shades[0] != msg.Shades[0] || back.ShadeMap["a"] != msg.ShadeMap["a"] || back.Count != 5 {
			t.Errorf("FromBytes of %s gave %v", data, back)
		}
	}
}
