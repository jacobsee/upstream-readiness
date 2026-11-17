# Build from the repo root: docker build -f plugin-greeter/Dockerfile .

FROM node:22-bookworm-slim AS web
WORKDIR /src/plugin-greeter/web
COPY plugin-greeter/web/package.json plugin-greeter/web/package-lock.json ./
RUN npm ci
COPY plugin-greeter/web/ ./
RUN npm run build

FROM golang:1.25-bookworm AS build
WORKDIR /src/plugin-greeter
COPY proto/ /src/proto/
COPY pluginkit/ /src/pluginkit/
COPY plugin-greeter/go.mod plugin-greeter/go.sum ./
RUN go mod download
COPY plugin-greeter/ ./
COPY --from=web /src/plugin-greeter/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/plugin-greeter .

FROM alpine:3.22
COPY --from=build /out/plugin-greeter /usr/local/bin/plugin-greeter
USER 65532:65532
EXPOSE 9000
ENTRYPOINT ["/usr/local/bin/plugin-greeter"]
