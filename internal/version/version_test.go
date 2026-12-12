package version

import "testing"

func TestString(t *testing.T) {
	old := Version
	defer func() { Version = old }()
	Version = "v9.9.9"
	if String() != "v9.9.9" {
		t.Fatal(String())
	}
	Version = ""
	if String() == "" {
		t.Fatal("empty version")
	}
}
