package main

import (
	"bytes"
	"context"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	for _, tt := range []struct{ name, describe, module, want string }{
		{"the git describe of a make build wins", "v0.1.0", "v0.0.9", "v0.1.0"},
		{"past a tag and dirty, as describe says", "v0.1.0-12-gabc1234-dirty", "", "v0.1.0-12-gabc1234-dirty"},
		{"go install module@tag reports the tag", "", "v0.1.0", "v0.1.0"},
		{"go's devel placeholder is not a version", "", "(devel)", "devel"},
		{"nothing known", "", "", "devel"},
	} {
		if got := resolveVersion(tt.describe, tt.module); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// The version command and the --version flag print the same line.
func TestVersionCommandAndFlag(t *testing.T) {
	prev := gitDescribe
	gitDescribe = "v9.9.9"
	t.Cleanup(func() { gitDescribe = prev })
	for _, args := range [][]string{{"version"}, {"--version"}} {
		var out, errOut bytes.Buffer
		if err := execute(context.Background(), args, &out, &errOut); err != nil || out.String() != "investor v9.9.9\n" || errOut.Len() != 0 {
			t.Fatalf("%v: out=%q stderr=%q err=%v", args, out.String(), errOut.String(), err)
		}
	}
}
