# Build from the repo root: docker build -f orchestrator/Dockerfile .

FROM node:22-bookworm-slim AS web
WORKDIR /src/orchestrator/web
COPY orchestrator/web/package.json orchestrator/web/package-lock.json ./
RUN npm ci
COPY orchestrator/web/ ./
RUN npm run build

FROM golang:1.27-bookworm AS build
WORKDIR /src/orchestrator
COPY proto/ /src/proto/
COPY orchestrator/go.mod orchestrator/go.sum ./
RUN go mod download
COPY orchestrator/ ./
COPY --from=web /src/orchestrator/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orchestrator .

# Alpine rather than scratch: the chart's wait-for-plugins init container
# runs this image's `nc`, so the chart needs no extra image for it.
FROM alpine:3.22
COPY --from=build /out/orchestrator /usr/local/bin/orchestrator
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/orchestrator"]
