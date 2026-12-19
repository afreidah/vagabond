# -------------------------------------------------------------------------------
# Guardrails Demo Server
#
# Author: Alex Freidah
#
# A dev server that asks the guardrails plugin about every job it is given. The
# provider is a fake, so nothing runs and no account is needed. Start the plugin
# first, then the server, from this directory:
#
#   bundle exec ruby guardrails.rb &
#   vagabond server -dev -config server.hcl &
#   vagabond job register lint.vagabond.hcl
# -------------------------------------------------------------------------------

namespace "ci" {}

provider "homelab" {
  type = "fake-container"
}

job_plugin "guardrails" {
  address = "127.0.0.1:9000"
}
