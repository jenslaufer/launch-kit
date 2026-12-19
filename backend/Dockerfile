# CSS check: the committed iam/static/auth.css must match its source and the
# templates' classes. Fails with "auth.css is stale" otherwise.
FROM alpine:3.24 AS css
WORKDIR /src
COPY scripts/build-css.sh scripts/
COPY iam/styles iam/styles
COPY iam/templates iam/templates
COPY iam/static iam/static
RUN apk add --no-cache libstdc++ libgcc && sh scripts/build-css.sh --check

# Build stage
FROM golang:1.27-alpine AS builder

WORKDIR /build

# Cache dependency downloads separately from source compilation
COPY go.mod go.sum* ./
RUN go mod download

COPY . .
# Depend on the css stage so BuildKit cannot skip the check.
COPY --from=css /src/iam/static/auth.css /tmp/css-checked

ARG COMMIT=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X github.com/jenslaufer/launch-kit/iam.Commit=${COMMIT}" -o launch-kit .

# Runtime stage
FROM alpine:3.24
LABEL org.opencontainers.image.source="https://github.com/jenslaufer/launch-kit"

RUN apk add --no-cache ca-certificates wget \
    && addgroup -S iam \
    && adduser -S -G iam iam \
    && mkdir /data \
    && chown iam:iam /data

WORKDIR /app

COPY --from=builder /build/launch-kit .

VOLUME /data

ENV DATABASE_PATH=/data/launch-kit.db

EXPOSE 8080

USER iam

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:8080/platform/health || exit 1

ENTRYPOINT ["/app/launch-kit"]
