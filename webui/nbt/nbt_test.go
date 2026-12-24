package nbt

import (
	"bytes"
	"encoding/binary"
	"math"
	"reflect"
	"strings"
	"testing"
)

func sample() *LevelDat {
	return &LevelDat{StorageVersion: 10, Root: &Compound{Fields: []Field{
		{"LevelName", "Bedrock level"},
		{"GameType", int32(0)},
		{"RandomSeed", int64(-2704489821026883658)},
		{"Difficulty", int16(2)},
		{"flySpeed", float32(0.05)},
		{"precise", float64(math.Pi)},
		{"keepinventory", int8(1)},
		{"bytes", []byte{1, 2, 255}},
		{"ints", []int32{-1, 0, 1 << 30}},
		{"longs", []int64{math.MinInt64, math.MaxInt64}},
		{"lastOpenedWithVersion", &List{Elem: TagInt, Items: []any{int32(1), int32(26), int32(70)}}},
		{"empty", &List{Elem: TagEnd, Items: []any{}}},
		{"players", &List{Elem: TagCompound, Items: []any{&Compound{Fields: []Field{{"name", "Steve"}}}}}},
		{"experiments", &Compound{Fields: []Field{{"experiments_ever_used", int8(0)}}}},
		{"unicode ✓", "ünïcødé"},
	}}}
}

func TestRoundTrip(t *testing.T) {
	ld := sample()
	b, err := ld.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(b[4:]); int(got) != len(b)-8 {
		t.Errorf("header length %d, payload %d", got, len(b)-8)
	}
	back, err := ParseLevelDat(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ld, back) {
		t.Errorf("round trip changed the data:\n%#v\n%#v", ld.Root, back.Root)
	}
	again, _ := back.Marshal()
	if !bytes.Equal(b, again) {
		t.Error("encoding is not stable")
	}
}

func TestKnownEncoding(t *testing.T) {
	// a root compound named "" holding byte "a" = 1
	want := []byte{0x0a, 0, 0, 0x01, 1, 0, 'a', 1, 0}
	got, err := Encode("", &Compound{Fields: []Field{{"a", int8(1)}}})
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("Encode = % x, %v; want % x", got, err, want)
	}
}

func TestHostileInput(t *testing.T) {
	good, _ := sample().Marshal()
	// every truncation must fail cleanly
	for i := 8; i < len(good); i++ {
		b := append([]byte(nil), good[:i]...)
		binary.LittleEndian.PutUint32(b[4:], uint32(i-8))
		if _, err := ParseLevelDat(b); err == nil {
			t.Errorf("truncated to %d bytes: no error", i)
		}
	}

	header := func(body []byte) []byte {
		h := make([]byte, 8)
		binary.LittleEndian.PutUint32(h, 10)
		binary.LittleEndian.PutUint32(h[4:], uint32(len(body)))
		return append(h, body...)
	}
	cases := map[string][]byte{
		"length beyond the file": {10, 0, 0, 0, 0xff, 0xff, 0, 0, 0x0a, 0, 0, 0},
		"root is not a compound": header([]byte{0x01, 0, 0, 5}),
		"huge byte array":        header([]byte{0x0a, 0, 0, 0x07, 1, 0, 'x', 0xff, 0xff, 0xff, 0x7f, 0}),
		"negative array length":  header([]byte{0x0a, 0, 0, 0x0b, 1, 0, 'x', 0xff, 0xff, 0xff, 0xff, 0}),
		"huge list":              header([]byte{0x0a, 0, 0, 0x09, 1, 0, 'x', 0x04, 0xff, 0xff, 0xff, 0x0f, 0}),
		"unknown tag":            header([]byte{0x0a, 0, 0, 0x63, 1, 0, 'x', 0}),
		"list of end tags":       header([]byte{0x0a, 0, 0, 0x09, 1, 0, 'x', 0x00, 1, 0, 0, 0, 0}),
	}
	for name, b := range cases {
		if _, err := ParseLevelDat(b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}

	// deeply nested lists must not exhaust the stack
	var body []byte
	body = append(body, 0x0a, 0, 0, 0x09, 1, 0, 'x')
	for range 100000 {
		body = append(body, 0x09, 1, 0, 0, 0)
	}
	if _, err := ParseLevelDat(header(body)); err == nil || !strings.Contains(err.Error(), "deeply") {
		t.Errorf("deep nesting: %v", err)
	}
}

func TestParseScalar(t *testing.T) {
	for _, c := range []struct {
		tag  Tag
		in   string
		want any
		ok   bool
	}{
		{TagByte, "1", int8(1), true},
		{TagByte, "-128", int8(-128), true},
		{TagByte, "128", nil, false},
		{TagShort, " 300 ", int16(300), true},
		{TagInt, "2147483648", nil, false},
		{TagLong, "-9223372036854775808", int64(math.MinInt64), true},
		{TagInt, "1.5", nil, false},
		{TagFloat, "0.05", float32(0.05), true},
		{TagDouble, "1e3", float64(1000), true},
		{TagDouble, "abc", nil, false},
		{TagString, "hello", "hello", true},
		{TagString, "\xff", nil, false},
		{TagList, "1", nil, false},
	} {
		got, err := ParseScalar(c.tag, c.in)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("ParseScalar(%s, %q) = %v, %v", c.tag, c.in, got, err)
		}
		if c.ok {
			if back, _ := ParseScalar(c.tag, FormatScalar(got)); back != got {
				t.Errorf("FormatScalar(%v) does not parse back", got)
			}
		}
	}
}

func TestCompoundHelpers(t *testing.T) {
	c := &Compound{}
	c.Set("a", int8(1))
	c.Set("b", int8(2))
	c.Set("a", int8(3))
	if v, _ := c.Get("a"); v != int8(3) || len(c.Fields) != 2 || c.Fields[0].Name != "a" {
		t.Errorf("Set did not replace in place: %+v", c.Fields)
	}
	if !c.Delete("a") || c.Delete("a") || len(c.Fields) != 1 {
		t.Errorf("Delete: %+v", c.Fields)
	}
	if _, err := Encode("", &Compound{Fields: []Field{{"bad", 5}}}); err == nil {
		t.Error("Encode accepted an int")
	}
	if _, err := Encode("", &Compound{Fields: []Field{{"l", &List{Elem: TagInt, Items: []any{int8(1)}}}}}); err == nil {
		t.Error("Encode accepted a list item of the wrong type")
	}
}
