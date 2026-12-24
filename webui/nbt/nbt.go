// Package nbt reads and writes the little-endian NBT format that Minecraft Bedrock Edition uses in level.dat.
//
// Bedrock stores level.dat as an 8-byte header (storage version and payload length, both little-endian int32)
// followed by an uncompressed NBT compound whose numbers and string lengths are little-endian and fixed width.
// The network form with variable-length integers is not supported.
//
// Compounds keep the order of their fields so that a file that is read and written again is unchanged.
package nbt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Tag is the type of an NBT value.
type Tag byte

const (
	TagEnd Tag = iota
	TagByte
	TagShort
	TagInt
	TagLong
	TagFloat
	TagDouble
	TagByteArray
	TagString
	TagList
	TagCompound
	TagIntArray
	TagLongArray
)

var tagNames = [...]string{"end", "byte", "short", "int", "long", "float", "double", "byte_array", "string", "list", "compound", "int_array", "long_array"}

func (t Tag) String() string {
	if int(t) < len(tagNames) {
		return tagNames[t]
	}
	return fmt.Sprintf("tag(%d)", byte(t))
}

// ParseTag returns the tag with the given name, as returned by Tag.String.
func ParseTag(s string) (Tag, bool) {
	for i, n := range tagNames {
		if n == s && i != int(TagEnd) {
			return Tag(i), true
		}
	}
	return 0, false
}

// Scalar reports whether values of the tag are single numbers or strings.
func (t Tag) Scalar() bool {
	return t >= TagByte && t <= TagDouble || t == TagString
}

// A value is one of:
//
//	int8 (byte), int16 (short), int32 (int), int64 (long), float32 (float), float64 (double),
//	[]byte (byte_array), string, *List, *Compound, []int32 (int_array), []int64 (long_array)

// Field is a named value in a compound.
type Field struct {
	Name  string
	Value any
}

// Compound is an ordered set of named values.
type Compound struct {
	Fields []Field
}

// List holds values that all have the same tag.
type List struct {
	Elem  Tag
	Items []any
}

// TagOf returns the tag of a value, or TagEnd if v is not an NBT value.
func TagOf(v any) Tag {
	switch v.(type) {
	case int8:
		return TagByte
	case int16:
		return TagShort
	case int32:
		return TagInt
	case int64:
		return TagLong
	case float32:
		return TagFloat
	case float64:
		return TagDouble
	case []byte:
		return TagByteArray
	case string:
		return TagString
	case *List:
		return TagList
	case *Compound:
		return TagCompound
	case []int32:
		return TagIntArray
	case []int64:
		return TagLongArray
	}
	return TagEnd
}

// Get returns the value of the named field.
func (c *Compound) Get(name string) (any, bool) {
	for _, f := range c.Fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return nil, false
}

// Set replaces the value of the named field, or appends the field if the compound does not have it.
func (c *Compound) Set(name string, v any) {
	for i := range c.Fields {
		if c.Fields[i].Name == name {
			c.Fields[i].Value = v
			return
		}
	}
	c.Fields = append(c.Fields, Field{name, v})
}

// Delete removes the named field and reports whether it was there.
func (c *Compound) Delete(name string) bool {
	for i := range c.Fields {
		if c.Fields[i].Name == name {
			c.Fields = append(c.Fields[:i], c.Fields[i+1:]...)
			return true
		}
	}
	return false
}

// Compound returns the named field if it is a compound.
func (c *Compound) Compound(name string) (*Compound, bool) {
	v, ok := c.Get(name)
	if !ok {
		return nil, false
	}
	sub, ok := v.(*Compound)
	return sub, ok
}

// maxDepth bounds the nesting of compounds and lists, so a hostile file cannot exhaust the stack.
const maxDepth = 512

var errShort = errors.New("nbt: unexpected end of data")

type decoder struct {
	b   []byte
	off int
}

func (d *decoder) need(n int) ([]byte, error) {
	if n < 0 || n > len(d.b)-d.off {
		return nil, errShort
	}
	s := d.b[d.off : d.off+n]
	d.off += n
	return s, nil
}

func (d *decoder) u8() (byte, error) {
	s, err := d.need(1)
	if err != nil {
		return 0, err
	}
	return s[0], nil
}

func (d *decoder) u16() (uint16, error) {
	s, err := d.need(2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(s), nil
}

func (d *decoder) u32() (uint32, error) {
	s, err := d.need(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(s), nil
}

func (d *decoder) u64() (uint64, error) {
	s, err := d.need(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(s), nil
}

func (d *decoder) str() (string, error) {
	n, err := d.u16()
	if err != nil {
		return "", err
	}
	s, err := d.need(int(n))
	if err != nil {
		return "", err
	}
	return string(s), nil
}

// count reads an array or list length and checks that the remaining data can hold that many elements.
func (d *decoder) count(elemSize int) (int, error) {
	n, err := d.u32()
	if err != nil {
		return 0, err
	}
	l := int(int32(n))
	if l < 0 {
		return 0, fmt.Errorf("nbt: negative length %d", l)
	}
	if elemSize > 0 && l > (len(d.b)-d.off)/elemSize {
		return 0, errShort
	}
	return l, nil
}

func (d *decoder) value(t Tag, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("nbt: nested too deeply")
	}
	switch t {
	case TagByte:
		v, err := d.u8()
		return int8(v), err
	case TagShort:
		v, err := d.u16()
		return int16(v), err
	case TagInt:
		v, err := d.u32()
		return int32(v), err
	case TagLong:
		v, err := d.u64()
		return int64(v), err
	case TagFloat:
		v, err := d.u32()
		return math.Float32frombits(v), err
	case TagDouble:
		v, err := d.u64()
		return math.Float64frombits(v), err
	case TagByteArray:
		n, err := d.count(1)
		if err != nil {
			return nil, err
		}
		s, err := d.need(n)
		return append([]byte(nil), s...), err
	case TagString:
		return d.str()
	case TagList:
		et, err := d.u8()
		if err != nil {
			return nil, err
		}
		elem := Tag(et)
		if elem > TagLongArray {
			return nil, fmt.Errorf("nbt: unknown list element tag %d", et)
		}
		n, err := d.count(minSize(elem))
		if err != nil {
			return nil, err
		}
		if elem == TagEnd && n > 0 {
			return nil, errors.New("nbt: list of end tags")
		}
		l := &List{Elem: elem, Items: make([]any, 0, n)}
		for range n {
			v, err := d.value(elem, depth+1)
			if err != nil {
				return nil, err
			}
			l.Items = append(l.Items, v)
		}
		return l, nil
	case TagCompound:
		c := &Compound{}
		for {
			ft, err := d.u8()
			if err != nil {
				return nil, err
			}
			if Tag(ft) == TagEnd {
				return c, nil
			}
			if Tag(ft) > TagLongArray {
				return nil, fmt.Errorf("nbt: unknown tag %d", ft)
			}
			name, err := d.str()
			if err != nil {
				return nil, err
			}
			v, err := d.value(Tag(ft), depth+1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			c.Fields = append(c.Fields, Field{name, v})
		}
	case TagIntArray:
		n, err := d.count(4)
		if err != nil {
			return nil, err
		}
		a := make([]int32, n)
		for i := range a {
			v, _ := d.u32()
			a[i] = int32(v)
		}
		return a, nil
	case TagLongArray:
		n, err := d.count(8)
		if err != nil {
			return nil, err
		}
		a := make([]int64, n)
		for i := range a {
			v, _ := d.u64()
			a[i] = int64(v)
		}
		return a, nil
	}
	return nil, fmt.Errorf("nbt: unknown tag %d", byte(t))
}

// minSize is the smallest encoding of a value with the tag; it limits how many list elements a length may claim.
func minSize(t Tag) int {
	switch t {
	case TagByte:
		return 1
	case TagShort, TagString:
		return 2
	case TagInt, TagFloat, TagByteArray, TagIntArray, TagLongArray:
		return 4
	case TagLong, TagDouble:
		return 8
	case TagList:
		return 5
	case TagCompound:
		return 1
	}
	return 0
}

// Decode reads one named compound from b and returns it with its name and the number of bytes read.
func Decode(b []byte) (name string, root *Compound, n int, err error) {
	d := &decoder{b: b}
	t, err := d.u8()
	if err != nil {
		return "", nil, 0, err
	}
	if Tag(t) != TagCompound {
		return "", nil, 0, fmt.Errorf("nbt: the root is a %s, not a compound", Tag(t))
	}
	if name, err = d.str(); err != nil {
		return "", nil, 0, err
	}
	v, err := d.value(TagCompound, 0)
	if err != nil {
		return "", nil, 0, err
	}
	return name, v.(*Compound), d.off, nil
}

type encoder struct {
	b []byte
}

func (e *encoder) u16(v uint16) { e.b = binary.LittleEndian.AppendUint16(e.b, v) }
func (e *encoder) u32(v uint32) { e.b = binary.LittleEndian.AppendUint32(e.b, v) }
func (e *encoder) u64(v uint64) { e.b = binary.LittleEndian.AppendUint64(e.b, v) }

func (e *encoder) str(s string) error {
	if len(s) > math.MaxUint16 {
		return fmt.Errorf("nbt: string of %d bytes is too long", len(s))
	}
	e.u16(uint16(len(s)))
	e.b = append(e.b, s...)
	return nil
}

func (e *encoder) value(v any, depth int) error {
	if depth > maxDepth {
		return errors.New("nbt: nested too deeply")
	}
	switch x := v.(type) {
	case int8:
		e.b = append(e.b, byte(x))
	case int16:
		e.u16(uint16(x))
	case int32:
		e.u32(uint32(x))
	case int64:
		e.u64(uint64(x))
	case float32:
		e.u32(math.Float32bits(x))
	case float64:
		e.u64(math.Float64bits(x))
	case []byte:
		e.u32(uint32(len(x)))
		e.b = append(e.b, x...)
	case string:
		return e.str(x)
	case *List:
		elem := x.Elem
		e.b = append(e.b, byte(elem))
		e.u32(uint32(len(x.Items)))
		for i, it := range x.Items {
			if TagOf(it) != elem {
				return fmt.Errorf("nbt: list item %d is a %s in a list of %s", i, TagOf(it), elem)
			}
			if err := e.value(it, depth+1); err != nil {
				return err
			}
		}
	case *Compound:
		for _, f := range x.Fields {
			t := TagOf(f.Value)
			if t == TagEnd {
				return fmt.Errorf("nbt: %s: unsupported value %T", f.Name, f.Value)
			}
			e.b = append(e.b, byte(t))
			if err := e.str(f.Name); err != nil {
				return err
			}
			if err := e.value(f.Value, depth+1); err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
		}
		e.b = append(e.b, byte(TagEnd))
	case []int32:
		e.u32(uint32(len(x)))
		for _, n := range x {
			e.u32(uint32(n))
		}
	case []int64:
		e.u32(uint32(len(x)))
		for _, n := range x {
			e.u64(uint64(n))
		}
	default:
		return fmt.Errorf("nbt: unsupported value %T", v)
	}
	return nil
}

// Encode writes a named compound.
func Encode(name string, root *Compound) ([]byte, error) {
	e := &encoder{}
	e.b = append(e.b, byte(TagCompound))
	if err := e.str(name); err != nil {
		return nil, err
	}
	if err := e.value(root, 0); err != nil {
		return nil, err
	}
	return e.b, nil
}

// LevelDat is a Bedrock level.dat file.
type LevelDat struct {
	// StorageVersion is the first header field; the game uses it to tell the format of the world.
	StorageVersion int32
	Name           string
	Root           *Compound
}

const headerSize = 8

// ParseLevelDat reads a Bedrock level.dat file.
func ParseLevelDat(b []byte) (*LevelDat, error) {
	if len(b) < headerSize {
		return nil, errors.New("level.dat is too short")
	}
	version := int32(binary.LittleEndian.Uint32(b))
	length := int(int32(binary.LittleEndian.Uint32(b[4:])))
	if length < 0 || length > len(b)-headerSize {
		return nil, fmt.Errorf("level.dat claims %d bytes of data but has %d", length, len(b)-headerSize)
	}
	name, root, _, err := Decode(b[headerSize : headerSize+length])
	if err != nil {
		return nil, err
	}
	return &LevelDat{StorageVersion: version, Name: name, Root: root}, nil
}

// Marshal encodes the file with a header that matches the new length.
func (l *LevelDat) Marshal() ([]byte, error) {
	body, err := Encode(l.Name, l.Root)
	if err != nil {
		return nil, err
	}
	out := make([]byte, headerSize, headerSize+len(body))
	binary.LittleEndian.PutUint32(out, uint32(l.StorageVersion))
	binary.LittleEndian.PutUint32(out[4:], uint32(len(body)))
	return append(out, body...), nil
}

// FormatScalar returns a scalar value as text that ParseScalar accepts.
func FormatScalar(v any) string {
	switch x := v.(type) {
	case int8, int16, int32, int64:
		return fmt.Sprint(x)
	case float32:
		return fmt.Sprint(x)
	case float64:
		return fmt.Sprint(x)
	case string:
		return x
	}
	return ""
}

// ParseScalar converts text to a value of the given scalar tag.
func ParseScalar(t Tag, s string) (any, error) {
	var bits int
	switch t {
	case TagByte:
		bits = 8
	case TagShort:
		bits = 16
	case TagInt:
		bits = 32
	case TagLong:
		bits = 64
	case TagFloat:
		f, err := parseFloat(s, 32)
		return float32(f), err
	case TagDouble:
		return parseFloat(s, 64)
	case TagString:
		if !utf8.ValidString(s) {
			return nil, errors.New("the text is not valid UTF-8")
		}
		if len(s) > math.MaxUint16 {
			return nil, errors.New("the text is too long")
		}
		return s, nil
	default:
		return nil, fmt.Errorf("a %s cannot be edited as text", t)
	}
	n, err := parseInt(s, bits)
	if err != nil {
		return nil, err
	}
	switch t {
	case TagByte:
		return int8(n), nil
	case TagShort:
		return int16(n), nil
	case TagInt:
		return int32(n), nil
	}
	return n, nil
}

func parseInt(s string, bits int) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, bits)
	if err != nil {
		return 0, fmt.Errorf("%q is not a whole number that fits in %d bits", s, bits)
	}
	return n, nil
}

func parseFloat(s string, bits int) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), bits)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return f, nil
}
