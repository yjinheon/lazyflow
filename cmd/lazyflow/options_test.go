package main

import (
	"testing"

	"github.com/yjinheon/lazyflow/internal/app"
)

func TestParseOptions(t *testing.T) {
	if o, err := parseOptions([]string{"-server", "prod", "-read-only"}); err != nil || o != (options{server: "prod", readOnly: true}) {
		t.Errorf("%+v %v", o, err)
	}
	if o, err := parseOptions(nil); err != nil || o != (options{}) {
		t.Errorf("%+v %v", o, err)
	}
	// Each would otherwise start on the default server, or without read-only mode.
	for _, args := range [][]string{
		{"prod"}, {"extra", "-read-only"}, {"-read-only", "true", "-server", "prod"}, {"-server", ""}, {"-server="}, {"-server"}, {"-readonly"},
	} {
		if o, err := parseOptions(args); err == nil {
			t.Errorf("%q accepted as %+v", args, o)
		}
	}
}

func TestNewClientKeepsReadOnly(t *testing.T) {
	if !newClient(app.AirflowConfig{ReadOnly: true}).ReadOnly() || newClient(app.AirflowConfig{}).ReadOnly() {
		t.Error("read_only does not reach the client")
	}
}
