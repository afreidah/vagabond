# -------------------------------------------------------------------------------
# Web Service - an HTTP service deployed to every admitted provider
#
# Author: Alex Freidah
#
# Deploys one image as a scale-to-zero endpoint on each provider its routing
# admits. Callers reach it at thumbnailer.<namespace>.<proxy domain>, or at a
# hostname of its own; each request goes to the provider ranking picks, and is
# charged against that provider's pools.
# -------------------------------------------------------------------------------

job "thumbnailer" {
  type = "service"

  # ---------------------------------------------------------------------------
  # Routing
  #
  # The same admission as a batch job: only providers in the free group take a
  # deployment. Among those, each request goes to the best ranked one with
  # allowance left.
  # ---------------------------------------------------------------------------

  routing {
    constraint {
      attribute = "provider.meta.groups"
      operator  = "set_contains"
      value     = "free"
    }
  }

  task "web" {
    driver = "container"

    config {
      image = "registry.example.com/thumbnailer:v3"
    }

    resources {
      cpu    = 1000
      memory = 512
    }

    # -------------------------------------------------------------------------
    # Service
    #
    # The port the image listens on, how many requests one instance takes at
    # once, and the most instances one provider runs. A public service takes
    # requests without a token; the check is what an instance answers before
    # it takes traffic.
    # -------------------------------------------------------------------------

    service {
      port          = 8080
      concurrency   = 50
      max_instances = 3
      access        = "public"
      hostnames     = ["thumbs.example.com"]

      check {
        path = "/healthz"
      }
    }
  }
}
