// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

// A message with a (spec.sensitive) leaf in its tree, directly or through a
// nested message, gets no <t>_save_json / _save_yaml / _save_toml: each wrote
// it, secrets in clear text, to a file (CodeQL
// py/clear-text-storage-sensitive-data on generated/, tacplus#1238). Its to_*
// and load_* stay, and a message with no sensitive leaf keeps all of them.
func TestSerializationSensitiveMessageHasNoSaveHelpers(t *testing.T) {
	sens := map[string]model.AnnotationValue{"sensitive": {Type: model.AnnotationTypeBool}}
	files := []model.ProtoFile{{Package: "acct", Messages: []model.Message{
		{Name: "PasswordChange", Fields: []model.Field{
			{Name: "user_id", Type: "string", Number: 1},
			{Name: "new_password", Type: "string", Number: 2, Annotations: sens},
		}},
		{Name: "ChangeEnvelope", Fields: []model.Field{
			{Name: "change", Type: "PasswordChange", Number: 1, IsMessage: true},
		}},
		{Name: "Profile", Fields: []model.Field{
			{Name: "display_name", Type: "string", Number: 1},
		}},
	}}}
	ix := parser.NewSensitiveIndex(files, parser.NewMessageResolver(files))
	var b strings.Builder
	if err := writeSerialization(&b, files[0], "acct", ix); err != nil {
		t.Fatalf("writeSerialization: %v", err)
	}
	got := b.String()

	for _, prefix := range []string{"password_change", "change_envelope"} {
		for _, f := range []string{"save_json", "save_yaml", "save_toml"} {
			if strings.Contains(got, "def "+prefix+"_"+f+"(") {
				t.Errorf("sensitive message: %s_%s is emitted", prefix, f)
			}
		}
		for _, f := range []string{"to_json", "to_yaml", "to_toml", "load_json", "load_yaml", "load_toml"} {
			if !strings.Contains(got, "def "+prefix+"_"+f+"(") {
				t.Errorf("sensitive message: %s_%s is missing", prefix, f)
			}
		}
		if !strings.Contains(got, "no "+prefix+"_save_*\n") {
			t.Errorf("sensitive message %s: no comment says why it has no save helper", prefix)
		}
	}
	for _, f := range []string{"save_json", "save_yaml", "save_toml", "load_toml"} {
		if !strings.Contains(got, "def profile_"+f+"(") {
			t.Errorf("plain message: profile_%s is missing", f)
		}
	}
	if strings.Contains(got, "f.write(data)\n# Profile") || strings.Contains(got, "no profile_save_*") {
		t.Errorf("plain message: carries the sensitive comment:\n%s", got)
	}
}
