FROM golang:1.27-alpine3.24 AS builder

# VERSION is build-time only: an ARG is scoped to the stage that declares it,
# so the final stage below cannot see it. The value is baked into the binary
# via ldflags; override with: docker build --build-arg VERSION=v1.2.3 .
ARG VERSION=dev

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=${VERSION:-dev}" -o manual-manager .

FROM alpine:3.24

RUN apk add --no-cache ca-certificates

WORKDIR /app

COPY --from=builder /app/manual-manager .
COPY --from=builder /app/templates ./templates

RUN addgroup -S -g 10001 app && adduser -S -D -H -u 10001 -G app app \
    && mkdir -p uploads data \
    && chown -R app:app uploads data

EXPOSE 8080

ENV PORT=8080

USER app

CMD ["./manual-manager", "-db", "data/manuals.db", "-addr", "0.0.0.0"]
