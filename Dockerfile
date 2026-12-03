# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
ENV GOTOOLCHAIN=auto
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.Version=${VERSION}" -o /out/kernus .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=builder /out/kernus /usr/local/bin/kernus

ENV KERNUS_DB_PATH=/data/kernus.db \
    KERNUS_WEB_ADDR=:8080

VOLUME ["/data"]
EXPOSE 8080

ENTRYPOINT ["kernus"]
CMD ["run", "-c", "/etc/kernus/kernus.yaml"]
