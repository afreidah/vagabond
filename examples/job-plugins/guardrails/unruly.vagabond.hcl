# -------------------------------------------------------------------------------
# Unruly - a job the guardrails plugin refuses
#
# Author: Alex Freidah
#
# Breaks each of the plugin's rules for namespace ci: it checks out a
# repository outside the allowed ones, carries an AWS key in its environment,
# runs an image tagged latest and asks for private networks. The key is AWS's
# documented example, a credential in shape only.
# -------------------------------------------------------------------------------

job "unruly" {
  namespace = "ci"

  task "build" {
    driver = "container"

    source {
      type        = "git"
      repository  = "https://github.com/someone/else.git"
      destination = "/workspace"
    }

    config {
      image = "golang:latest"
      args  = ["build", "./..."]
    }

    env {
      AWS_ACCESS_KEY_ID = "AKIAIOSFODNN7EXAMPLE"
    }

    network {
      private = true
    }

    timeout = "10m"
  }
}
