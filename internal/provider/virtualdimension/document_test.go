package virtualdimension

import (
	"os"
	"reflect"
	"testing"
)

func TestColumnForName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Product": "virtual_product", " Team A-1 ": "virtual_teama1", "Équipe_FR": "virtual_quipefr",
		"\u212Aelvin": "virtual_kelvin", "\u0130stanbul": "virtual_istanbul",
	} {
		if got, err := columnForName(name); err != nil || got != want {
			t.Errorf("columnForName(%q) = %q, %v, want %q", name, got, err, want)
		}
	}
	if _, err := columnForName("日本"); err == nil {
		t.Error("a name without a letter or digit must be refused")
	}
}

func TestParseContentKeepsTextAsWritten(t *testing.T) {
	t.Parallel()
	document, _, err := parseContent(`
name: P
rules:
  - allocation:
      dimensionValue: 2026-01-01
      weight: 40
      mapping: { 012345678901: Payments, 2026-01-01: b, true: c }
`)
	if err != nil {
		t.Fatal(err)
	}
	got := document["rules"].([]any)[0].(object)["allocation"]
	want := object{
		"dimensionValue": "2026-01-01", "weight": float64(40),
		"mapping": object{"012345678901": "Payments", "2026-01-01": "b", "true": "c"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("allocation = %v, want %v", got, want)
	}
}

func TestDocsExamplesParse(t *testing.T) {
	t.Parallel()
	directory := "../../../examples/resources/costory_virtual_dimension/dimensions"
	files, err := os.ReadDir(directory)
	if err != nil || len(files) == 0 {
		t.Fatalf("no example: %v", err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(directory + "/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := parseContent(string(raw)); err != nil {
			t.Errorf("%s: %v", file.Name(), err)
		}
	}
}
