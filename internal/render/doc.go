// Package render renders a task's templates at submit into the values its
// environment gains for that submission. A task with a vault block is logged
// in to Vault with an identity signed for the execution, its templates read
// secrets through that login, and the login is revoked before the task is
// handed to its provider.
//
// No rendered value reaches an error: Go's template engine and the KEY=value
// parser both print values in their messages, so every error here is rebuilt
// from the template's number and line, or from what Vault was asked.
package render
