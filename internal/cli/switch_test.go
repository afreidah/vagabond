// -------------------------------------------------------------------------------
// Disable, Enable and Drain Tests
//
// Author: Alex Freidah
//
// Turning providers and agent nodes off and on, and draining a node, against a
// server with every store in memory and a real agent where a node is needed.
// Other servers seeing the change through a shared store, and a drain's
// workloads moving elsewhere, are covered in the integration layer.
// -------------------------------------------------------------------------------

package cli

import (
	"strings"
	"testing"
)

// Disabling a provider says so, provider status then shows when, and enabling
// it says it is healthy again.
func TestProviderSwitch_DisableThenEnable(t *testing.T) {
	s := serve(t, meteredConfig)

	code, stdout, stderr := s.at([]string{"provider", "disable"}, "open")
	if code != ExitSuccess || !strings.Contains(stdout, `Provider "open" is now disabled.`) {
		t.Fatalf("provider disable: exit %d\n%s%s", code, stdout, stderr)
	}

	code, stdout, stderr = s.at([]string{"provider", "status"}, "open")
	if code != ExitSuccess || !strings.Contains(stdout, "Disabled = at ") {
		t.Errorf("provider status: exit %d, want when it was disabled\n%s%s", code, stdout, stderr)
	}

	code, stdout, stderr = s.at([]string{"provider", "enable"}, "open")
	if code != ExitSuccess || !strings.Contains(stdout, `Provider "open" is now healthy.`) {
		t.Errorf("provider enable: exit %d\n%s%s", code, stdout, stderr)
	}
}

// Enabling a provider the configuration file turns off fails with the
// server's reason.
func TestProviderSwitch_EnableRefusesTheConfiguration(t *testing.T) {
	s := serve(t, `
provider "off" {
  type    = "fake-container"
  enabled = false
}
`)

	code, _, stderr := s.at([]string{"provider", "enable"}, "off")
	if code != ExitFailure || !strings.Contains(stderr, "configuration file") {
		t.Errorf("provider enable: exit %d, want the configuration named\n%s", code, stderr)
	}
}

// Each of the four commands has its own help and synopsis.
func TestSwitch_EachHasItsOwnHelp(t *testing.T) {
	synopses := map[string]bool{}

	for _, kind := range []*switchable{providers, agentNodes} {
		for _, enable := range []bool{false, true} {
			c := &SwitchCommand{kind: kind, enable: enable}

			verb := "disable"
			if enable {
				verb = "enable"
			}

			if want := "Usage: vagabond " + kind.noun + " " + verb; !strings.HasPrefix(c.Help(), want) {
				t.Errorf("help = %q, want it to start %q", c.Help(), want)
			}

			synopses[c.Synopsis()] = true
		}
	}

	if len(synopses) != 4 {
		t.Errorf("synopses = %v, want four apart", synopses)
	}
}

// Disabling a connected node says so and node status then shows it, draining
// it says when its workloads are stopped, and enabling it says it is enabled
// again.
func TestNodeSwitch_DisableDrainEnable(t *testing.T) {
	s := serve(t, meteredConfig)
	s.join(t, "box1")

	code, stdout, stderr := s.at([]string{"node", "disable"}, "box1")
	if code != ExitSuccess || !strings.Contains(stdout, `Node "box1" is now disabled.`) {
		t.Fatalf("node disable: exit %d\n%s%s", code, stdout, stderr)
	}

	code, stdout, stderr = s.at([]string{"node", "status"})
	if code != ExitSuccess || !strings.Contains(stdout, "disabled") {
		t.Errorf("node status: exit %d, want box1 disabled\n%s%s", code, stdout, stderr)
	}

	code, stdout, stderr = s.at([]string{"node", "drain"}, "-deadline", "30m", "box1")
	if code != ExitSuccess || !strings.Contains(stdout, `Node "box1" is draining: workloads still running at `) ||
		!strings.Contains(stdout, "(in 30m0s)") {
		t.Errorf("node drain: exit %d, want the deadline 30m away\n%s%s", code, stdout, stderr)
	}

	code, stdout, stderr = s.at([]string{"node", "enable"}, "box1")
	if code != ExitSuccess || !strings.Contains(stdout, `Node "box1" is now enabled.`) {
		t.Errorf("node enable: exit %d\n%s%s", code, stdout, stderr)
	}
}

// A node not connected to the server asked fails each command with the
// server's reason, naming it.
func TestNodeSwitch_UnknownNode(t *testing.T) {
	s := serve(t, meteredConfig)

	for _, verb := range []string{"disable", "enable", "drain"} {
		code, _, stderr := s.at([]string{"node", verb}, "nope")
		if code != ExitFailure || !strings.Contains(stderr, `no node named "nope"`) {
			t.Errorf("node %s: exit %d, want the node named\n%s", verb, code, stderr)
		}
	}
}

// A negative drain deadline is refused before the server is asked.
func TestNodeDrain_RefusesANegativeDeadline(t *testing.T) {
	code, _, stderr := run("node", "drain", "-deadline", "-1m", "box1")
	if code != ExitFailure || !strings.Contains(stderr, "Invalid -deadline -1m0s") {
		t.Errorf("node drain -deadline -1m: exit %d\n%s", code, stderr)
	}
}
