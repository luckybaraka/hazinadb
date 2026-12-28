// Package tuple encodes typed values as bytes that sort in the same order as
// the values. Comparing two encoded tuples of the same types with bytes.Compare
// gives the same result as comparing the tuples value by value.
package tuple

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
)

// Type identifies the type of a Value. The number is stored on disk.
type Type uint8

// Supported types.
const (
	Int  Type = 1
	Text Type = 2
	Bool Type = 3
)

func (t Type) String() string {
	switch t {
	case Int:
		return "INT"
	case Text:
		return "TEXT"
	case Bool:
		return "BOOL"
	}
	return fmt.Sprintf("type %d", uint8(t))
}

// Value is one typed value. The zero Value has no type and cannot be encoded.
type Value struct {
	kind Type
	num  int64 // Int, or 0 and 1 for Bool
	text string
}

// NewInt returns an Int value.
func NewInt(v int64) Value { return Value{kind: Int, num: v} }

// NewText returns a Text value.
func NewText(v string) Value { return Value{kind: Text, text: v} }

// NewBool returns a Bool value.
func NewBool(v bool) Value {
	if v {
		return Value{kind: Bool, num: 1}
	}
	return Value{kind: Bool}
}

// Type returns the type of the value.
func (v Value) Type() Type { return v.kind }

// Int returns the content of an Int value.
func (v Value) Int() int64 { return v.num }

// Text returns the content of a Text value.
func (v Value) Text() string { return v.text }

// Bool returns the content of a Bool value.
func (v Value) Bool() bool { return v.num != 0 }

func (v Value) String() string {
	switch v.kind {
	case Int:
		return strconv.FormatInt(v.num, 10)
	case Bool:
		return strconv.FormatBool(v.Bool())
	}
	return v.text
}

// Compare orders two values of the same type.
func Compare(a, b Value) int {
	return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.num, b.num), cmp.Compare(a.text, b.text))
}

// Text is stored with every zero byte escaped as 00 FF and ends with 00 01.
// The terminator sorts below every escaped zero and every other byte, so "a"
// sorts before "a\x00" and "ab".
const (
	escaped    = 0xff
	terminator = 0x01
)

// ErrInvalid reports bytes that are not a valid encoding.
var ErrInvalid = errors.New("tuple: invalid encoding")

// Append adds the encoding of each value to buf. Every value starts with its
// type byte.
func Append(buf []byte, values ...Value) []byte {
	for _, v := range values {
		buf = append(buf, byte(v.kind))
		switch v.kind {
		case Int:
			// Flipping the sign bit makes negative numbers sort first.
			buf = binary.BigEndian.AppendUint64(buf, uint64(v.num)^(1<<63))
		case Bool:
			buf = append(buf, byte(v.num))
		case Text:
			for i := range len(v.text) {
				if buf = append(buf, v.text[i]); v.text[i] == 0 {
					buf = append(buf, escaped)
				}
			}
			buf = append(buf, 0, terminator)
		default:
			panic("tuple: encoding a value without a type")
		}
	}
	return buf
}

// Decode reads all values in buf.
func Decode(buf []byte) ([]Value, error) {
	var out []Value
	for len(buf) > 0 {
		kind := Type(buf[0])
		buf = buf[1:]
		switch {
		case kind == Int && len(buf) >= 8:
			out = append(out, NewInt(int64(binary.BigEndian.Uint64(buf)^(1<<63))))
			buf = buf[8:]
		case kind == Bool && len(buf) >= 1 && buf[0] <= 1:
			out = append(out, NewBool(buf[0] == 1))
			buf = buf[1:]
		case kind == Text:
			text, rest, err := decodeText(buf)
			if err != nil {
				return nil, err
			}
			out = append(out, NewText(text))
			buf = rest
		default:
			return nil, ErrInvalid
		}
	}
	return out, nil
}

func decodeText(buf []byte) (string, []byte, error) {
	var text []byte
	for {
		i := bytes.IndexByte(buf, 0)
		if i < 0 || i+1 == len(buf) {
			return "", nil, ErrInvalid
		}
		text = append(text, buf[:i]...)
		mark := buf[i+1]
		buf = buf[i+2:]
		switch mark {
		case terminator:
			return string(text), buf, nil
		case escaped:
			text = append(text, 0)
		default:
			return "", nil, ErrInvalid
		}
	}
}

// PrefixEnd returns a key that sorts after every key made of prefix followed by
// more encoded values, and before any other key that is greater than prefix.
func PrefixEnd(prefix []byte) []byte {
	return append(bytes.Clone(prefix), 0xff)
}
