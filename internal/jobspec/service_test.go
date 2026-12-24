// -------------------------------------------------------------------------------
// Service Validation Tests
//
// Author: Alex Freidah
//
// A clean service job passes, and each rule a service job adds fires on a job
// that breaks it, with the message naming what to change.
// -------------------------------------------------------------------------------

package jobspec

import (
	"strings"
	"testing"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// minimalService is the smallest valid service job.
const minimalService = `
job "thumbnailer" {
  type = "service"

  task "web" {
    driver = "container"

    config {
      image = "alpine:latest"
    }

    service {
      port = 8080
    }
  }
}
`

// serviceWith replaces the minimal service's service block with body.
func serviceWith(body string) string {
	return strings.Replace(minimalService, "service {\n      port = 8080\n    }", body, 1)
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// A service job with every attribute set, one with only a port, and one
// reading Vault through its templates, validate.
func TestValidate_ServiceIsClean(t *testing.T) {
	full := serviceWith(`service {
      port          = 8080
      concurrency   = 50
      max_instances = 3
      access        = "public"
      hostnames     = ["thumbs.example.com", "img"]

      check {
        path = "/healthz"
      }
    }`)

	secrets := strings.Replace(minimalService, `driver = "container"`, `driver = "container"

    vault {}

    template {
      data        = "{{ with secret \"kv/data/web\" }}{{ .Data.data.key }}{{ end }}"
      destination = "secrets/key"
    }`, 1)

	for name, src := range map[string]string{"minimal": minimalService, "full": full, "secrets": secrets} {
		if found := validate(t, src, nil); len(found) > 0 {
			t.Errorf("%s: a valid service job was refused: %v", name, found)
		}
	}
}

// Each rule a service job adds is reported with what to change.
func TestValidate_ServiceRules(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		fragments []string
	}{
		{"two tasks", strings.Replace(minimalService, "  task \"web\" {",
			"  task \"other\" {\n    driver = \"container\"\n    config {\n      image = \"alpine\"\n    }\n"+
				"    service {\n      port = 80\n    }\n  }\n\n  task \"web\" {", 1),
			[]string{"Too many tasks", "declares 2"}},
		{"periodic", strings.Replace(minimalService, `type = "service"`,
			"type = \"service\"\n\n  periodic {\n    crons = [\"@daily\"]\n  }", 1),
			[]string{"Periodic service", "Remove the periodic block"}},
		{"parameterized", strings.Replace(minimalService, `type = "service"`,
			"type = \"service\"\n\n  parameterized {}", 1),
			[]string{"Parameterized service"}},
		{"timeout", strings.Replace(minimalService, `driver = "container"`,
			"driver = \"container\"\n    timeout = \"5m\"", 1),
			[]string{"Timeout on a service"}},
		{"retry", strings.Replace(minimalService, `driver = "container"`,
			"driver = \"container\"\n\n    retry {\n      attempts = 2\n    }", 1),
			[]string{"Retry on a service"}},
		{"function driver", strings.Replace(minimalService, `driver = "container"`, `driver = "function"`, 1),
			[]string{"Unsupported service driver", `"container"`}},
		{"no service block", serviceWith(""), []string{"Missing service block", "port"}},
		{"port zero", serviceWith("service {\n      port = 0\n    }"), []string{"Invalid service port", "1 to 65535"}},
		{"port too high", serviceWith("service {\n      port = 70000\n    }"), []string{"Invalid service port"}},
		{"concurrency", serviceWith("service {\n      port = 80\n      concurrency = 0\n    }"),
			[]string{"Invalid service concurrency", "80"}},
		{"max_instances", serviceWith("service {\n      port = 80\n      max_instances = 0\n    }"),
			[]string{"Invalid service max_instances", "1"}},
		{"access", serviceWith("service {\n      port = 80\n      access = \"open\"\n    }"),
			[]string{"Unknown service access", "token, public"}},
		{"check path", serviceWith("service {\n      port = 80\n      check {\n        path = \"healthz\"\n      }\n    }"),
			[]string{"Invalid service check", "/healthz"}},
		{"uppercase hostname", serviceWith("service {\n      port = 80\n      hostnames = [\"Thumbs.example.com\"]\n    }"),
			[]string{"Invalid service hostname", "lowercase"}},
		{"hostname label", serviceWith("service {\n      port = 80\n      hostnames = [\"-a.example.com\"]\n    }"),
			[]string{"Invalid service hostname"}},
		{"empty label", serviceWith("service {\n      port = 80\n      hostnames = [\"a..com\"]\n    }"),
			[]string{"Invalid service hostname"}},
		{"duplicate hostname", serviceWith("service {\n      port = 80\n      hostnames = [\"a.com\", \"a.com\"]\n    }"),
			[]string{"Duplicate service hostname"}},
		{"service in a batch job", strings.Replace(minimalService, `type = "service"`, `type = "batch"`, 1),
			[]string{"Service block in a batch job", `"service"`}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found := validate(t, tc.src, nil)
			if !mentions(found, tc.fragments...) {
				t.Errorf("want a diagnostic mentioning %q, got %v", tc.fragments, found)
			}
		})
	}
}

// A hostname at DNS's length limits passes, and one past them does not.
func TestValidHostname_Limits(t *testing.T) {
	label := strings.Repeat("a", maxLabel)

	cases := map[string]bool{
		label + ".com":                    true,
		label + "a.com":                   false,
		strings.Repeat("a.", 126) + "a":   true,
		strings.Repeat("a.", 127) + "a":   false,
		"":                                false,
		"under_score.com":                 false,
		"xn--bcher-kva.example":           true,
		"trailing-.example":               false,
		"8.8.8.8":                         true,
		"service.default.svc.example.com": true,
	}

	for name, want := range cases {
		if got := validHostname(name); got != want {
			t.Errorf("validHostname(%q) = %v, want %v", name, got, want)
		}
	}
}
