# syntax=docker/dockerfile:1
FROM golang:1.26.10-bookworm AS build

ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY public ./public
RUN go build -trimpath -ldflags="-s -w" -o /out/ip-query .

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
LABEL org.opencontainers.image.source="https://github.com/Ichinose520122/ip-query" \
      org.opencontainers.image.licenses="Apache-2.0"
ENV GIN_MODE=release
WORKDIR /app
COPY --from=build /out/ip-query /app/ip-query
COPY LICENSE /app/LICENSE
USER 65532:65532
EXPOSE 3000
ENTRYPOINT ["/app/ip-query"]
