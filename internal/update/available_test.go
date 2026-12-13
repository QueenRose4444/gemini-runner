package update_test

import "testing"

// --check reports Available only for a newer release, so the command can
// exit 10 for it and 0 otherwise.
func TestCheckOnlyAvailable(t *testing.T) {
	cases := []struct {
		name      string
		current   string
		tag       string
		available bool
	}{
		{"older build", "v0.1.0", "v0.2.0", true},
		{"up to date", "v0.2.0", "v0.2.0", false},
		{"newer build", "v0.3.0", "v0.2.0", false},
		{"dev build", "dev", "v0.2.0", false},
		{"non-semver tag", "v0.1.0", "v0.2", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, _, _ := runVersionCase(t, c.tag, c.current, false, "", true)
			if res.Available != c.available {
				t.Fatalf("Available = %v, want %v (%+v)", res.Available, c.available, res)
			}
			if res.Updated {
				t.Fatal("check installed something")
			}
		})
	}
}
