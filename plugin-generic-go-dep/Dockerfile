# Build from the repo root: docker build -f plugin-generic-go-dep/Dockerfile .

FROM node:22-bookworm-slim AS web
WORKDIR /src/plugin-generic-go-dep/web
COPY pluginkit/web/src/ /src/pluginkit/web/src/
COPY plugin-generic-go-dep/web/package.json plugin-generic-go-dep/web/package-lock.json ./
RUN npm ci
COPY plugin-generic-go-dep/web/ ./
RUN npm run build

FROM golang:1.25-bookworm AS build
WORKDIR /src/plugin-generic-go-dep
COPY proto/ /src/proto/
COPY pluginkit/ /src/pluginkit/
COPY plugin-generic-go-dep/go.mod plugin-generic-go-dep/go.sum ./
RUN go mod download
COPY plugin-generic-go-dep/ ./
COPY --from=web /src/plugin-generic-go-dep/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/plugin-generic-go-dep .

# The runtime keeps the Go toolchain: the plugin runs git, go, make and
# sh against the repos it clones. Add whatever those repos' make targets
# need with --build-arg EXTRA_APT_PACKAGES="...".
FROM golang:1.25-bookworm
ARG EXTRA_APT_PACKAGES=""
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      git openssh-client make tini libnss-wrapper rsync jq $EXTRA_APT_PACKAGES \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --uid 1000 --gid 0 --home-dir /var/lib/plugin --no-create-home plugin \
 && mkdir -p /var/lib/plugin \
 && chown 1000:0 /var/lib/plugin \
 && chmod 0775 /var/lib/plugin
COPY --from=build /out/plugin-generic-go-dep /usr/local/bin/plugin-generic-go-dep
COPY --chmod=0755 hack/docker/nss-entrypoint.sh /usr/local/bin/nss-entrypoint.sh
# The base image sets GOTOOLCHAIN=local, which fails on any repo whose
# go.mod asks for a newer Go than this one.
ENV GOTOOLCHAIN=auto
# A subdirectory of the mount: the startup sweep deletes everything in
# the work dir, and a volume root can hold lost+found.
ENV GODEP_WORK_DIR=/var/lib/plugin/work
USER 1000:0
EXPOSE 9100
# tini reaps the orphans make and sh leave behind, which the Go binary
# wouldn't do as PID 1.
ENTRYPOINT ["tini", "--", "/usr/local/bin/nss-entrypoint.sh", "/usr/local/bin/plugin-generic-go-dep"]
