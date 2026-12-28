package table

import (
	"reflect"
	"testing"

	"github.com/luckybaraka/hazinadb/internal/tuple"
)

func sample() *Table {
	return &Table{
		ID: 100, Name: "t",
		Columns:    []Column{{"a", tuple.Int}, {"b", tuple.Text}, {"c", tuple.Bool}},
		PrimaryKey: []int{1, 0},
		Indexes:    []Index{{101, "i", []int{2}}, {102, "j", []int{0, 2}}},
	}
}

func TestDefinitionRoundTrip(t *testing.T) {
	got, err := decode(sample().encode())
	if err != nil || !reflect.DeepEqual(got, sample()) {
		t.Fatalf("decode = %+v, %v", got, err)
	}
}

// A damaged definition must give an error, never a panic or an invalid table.
func FuzzDecodeDefinition(f *testing.F) {
	f.Add(sample().encode())
	f.Fuzz(func(t *testing.T, data []byte) {
		tab, err := decode(data)
		if err != nil {
			return
		}
		if err := tab.validate(); err != nil {
			t.Fatal(err)
		}
	})
}
