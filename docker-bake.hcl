# Builds every image from the repo root:
#
#   docker buildx bake
#   REGISTRY=registry.example.com/team TAG=0.1.0 docker buildx bake --push
#
# The chart's default image tag is its appVersion, so keep TAG in step
# with helm/upstream-readiness/Chart.yaml or set image.tag.

variable "REGISTRY" {
  default = "ghcr.io/jacobsee"
}

variable "TAG" {
  default = "0.1.0"
}

group "default" {
  targets = ["orchestrator", "plugin-greeter", "plugin-generic-go-dep", "plugin-upstream-rebase"]
}

target "orchestrator" {
  context    = "."
  dockerfile = "orchestrator/Dockerfile"
  tags       = ["${REGISTRY}/upstream-readiness-orchestrator:${TAG}"]
}

target "plugin-greeter" {
  context    = "."
  dockerfile = "plugin-greeter/Dockerfile"
  tags       = ["${REGISTRY}/upstream-readiness-plugin-greeter:${TAG}"]
}

target "plugin-generic-go-dep" {
  context    = "."
  dockerfile = "plugin-generic-go-dep/Dockerfile"
  tags       = ["${REGISTRY}/upstream-readiness-plugin-generic-go-dep:${TAG}"]
}

target "plugin-upstream-rebase" {
  context    = "."
  dockerfile = "plugin-upstream-rebase/Dockerfile"
  tags       = ["${REGISTRY}/upstream-readiness-plugin-upstream-rebase:${TAG}"]
}
