# -------------------------------------------------------------------------------
# Lint - a job the guardrails plugin changes, then allows
#
# Author: Alex Freidah
#
# Runs golangci-lint on this repository in namespace ci. Its image is on Docker
# Hub and its task sets no timeout, so the plugin pulls the image through the
# mirror and gives the task ci's 30m. It checks out an allowed repository, pins
# its image and carries no credential, so it passes validation. Its registry
# token is a secret the plugin fetches for ci as each run starts.
# -------------------------------------------------------------------------------

job "lint" {
  namespace = "ci"

  task "golangci" {
    driver = "container"

    source {
      type        = "git"
      repository  = "https://github.com/afreidah/vagabond.git"
      destination = "/workspace"
    }

    working_directory = "/workspace"

    config {
      image = "golangci/golangci-lint:v2.1"
      args  = ["run", "./..."]
    }

    secret "registry" {
      provider = "guardrails"
      path     = "ci/registry"
    }

    env {
      REGISTRY_TOKEN = "${secret.registry.token}"
    }

    resources {
      cpu    = 1000
      memory = 2048
    }
  }
}
