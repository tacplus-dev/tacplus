// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"regexp"
	"testing"
)

// The sys errors package's Go helpers are hand-written (errorsGoTmplBody), not
// rendered by serial.go.tmpl, so a strict REST decode that reaches an
// errors.Error field calls a helper only this body can supply (tacplus#1275):
// every <T>FromJSON here needs its <T>CheckJSONStrict.
func TestErrorsHelpersPairEveryFromJSONWithCheckJSONStrict(t *testing.T) {
	fromJSON := regexp.MustCompile(`(?m)^func (\w+)FromJSON\(data \[\]byte\)`)
	matches := fromJSON.FindAllStringSubmatch(errorsGoTmplBody, -1)
	if len(matches) == 0 {
		t.Fatal("errorsGoTmplBody declares no <T>FromJSON")
	}
	for _, m := range matches {
		strict := regexp.MustCompile(`(?m)^func ` + m[1] + `CheckJSONStrict\(data \[\]byte\) error \{`)
		if !strict.MatchString(errorsGoTmplBody) {
			t.Errorf("errorsGoTmplBody declares %sFromJSON but no %sCheckJSONStrict; a strict REST decode of a request carrying a %s does not compile", m[1], m[1], m[1])
		}
	}
}
