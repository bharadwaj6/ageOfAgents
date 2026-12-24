package pflag

import (
	"io"
	"strings"
	"testing"
)

func TestAccept(t *testing.T) {
	f := NewFlagSet("t", ContinueOnError)
	f.SetOutput(io.Discard)
	format := f.Enum("format", []string{"json", "yaml"}, "json", "output format")
	var color string
	f.EnumVar(&color, "color", []string{"red", "blue"}, "", "the color")
	if *format != "json" || f.Lookup("format").Value.Type() != "enum" {
		t.Errorf("default %q, type %q", *format, f.Lookup("format").Value.Type())
	}
	if u := f.FlagUsages(); !strings.Contains(u, "output format (one of: json, yaml) (default json)\n") {
		t.Errorf("usage:\n%s", u)
	}
	if err := f.Parse([]string{"--format=yaml", "--color", "blue"}); err != nil || *format != "yaml" || color != "blue" {
		t.Errorf("%v, format %q, color %q", err, *format, color)
	}
	err := f.Parse([]string{"--format=xml"})
	if err == nil || !strings.Contains(err.Error(), "json") || !strings.Contains(err.Error(), "yaml") {
		t.Errorf("error = %v", err)
	}
	if *format != "yaml" {
		t.Errorf("a refused value changed the flag to %q", *format)
	}
}
