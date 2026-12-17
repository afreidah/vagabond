// -------------------------------------------------------------------------------
// Command Registry
//
// Author: Alex Freidah
//
// Every command the binary answers to, in one map. Keys carry spaces because
// hashicorp/cli has no command tree: "job validate" is a key, not a child of
// "job", and the library derives the namespace from that spelling.
// -------------------------------------------------------------------------------

package cli

import "github.com/hashicorp/cli"

// Commands returns the command set, keyed by the words a user types. Every
// command but job validate, server and agent talks to a server's API.
func Commands(meta *Meta) map[string]cli.CommandFactory {
	return map[string]cli.CommandFactory{
		"job":              factory(&groupCommand{Meta: meta, synopsis: "Interact with jobs", help: jobHelp}),
		"job validate":     factory(&JobValidateCommand{Meta: meta}),
		"job plan":         factory(&JobPlanCommand{Meta: meta}),
		"job run":          factory(&JobRunCommand{Meta: meta}),
		"job register":     factory(&JobRegisterCommand{Meta: meta}),
		"job dispatch":     factory(&JobDispatchCommand{Meta: meta}),
		"job status":       factory(&JobStatusCommand{Meta: meta}),
		"job stop":         factory(&JobStopCommand{Meta: meta}),
		"job inspect":      factory(&JobInspectCommand{Meta: meta}),
		"job revert":       factory(&JobRevertCommand{Meta: meta}),
		"agent":            factory(&AgentCommand{Meta: meta}),
		"node":             factory(&groupCommand{Meta: meta, synopsis: "Interact with agent nodes", help: nodeHelp}),
		"node status":      factory(&NodeStatusCommand{Meta: meta}),
		"node disable":     factory(&SwitchCommand{Meta: meta, kind: agentNodes}),
		"node enable":      factory(&SwitchCommand{Meta: meta, kind: agentNodes, enable: true}),
		"node drain":       factory(&NodeDrainCommand{Meta: meta}),
		"provider":         factory(&groupCommand{Meta: meta, synopsis: "Interact with providers", help: providerHelp}),
		"provider status":  factory(&ProviderStatusCommand{Meta: meta}),
		"provider disable": factory(&SwitchCommand{Meta: meta, kind: providers}),
		"provider enable":  factory(&SwitchCommand{Meta: meta, kind: providers, enable: true}),
		"execution":        factory(&groupCommand{Meta: meta, synopsis: "Interact with executions", help: executionHelp}),
		"execution list":   factory(&ExecutionListCommand{Meta: meta}),
		"execution status": factory(&ExecutionStatusCommand{Meta: meta}),
		"execution logs":   factory(&ExecutionLogsCommand{Meta: meta}),
		"dispatch":         factory(&groupCommand{Meta: meta, synopsis: "Interact with dispatches", help: dispatchHelp}),
		"dispatch cancel":  factory(&DispatchCancelCommand{Meta: meta}),
		"dispatch list":    factory(&DispatchListCommand{Meta: meta}),
		"dispatch status":  factory(&DispatchStatusCommand{Meta: meta}),
		"event":            factory(&groupCommand{Meta: meta, synopsis: "Follow events", help: eventHelp}),
		"event stream":     factory(&EventStreamCommand{Meta: meta}),
		"system":           factory(&groupCommand{Meta: meta, synopsis: "Interact with the server as a whole", help: systemHelp}),
		"system gc":        factory(&SystemGCCommand{Meta: meta}),
		"server":           factory(&ServerCommand{Meta: meta}),
	}
}

// factory hands out a command already built. Each is a few fields around
// meta, so building every one costs nothing worth deferring.
func factory(c cli.Command) cli.CommandFactory {
	return func() (cli.Command, error) {
		return c, nil
	}
}
