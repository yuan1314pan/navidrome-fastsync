FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.mod main.go ./
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /fastsync .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /fastsync /usr/local/bin/fastsync
EXPOSE 4534
ENTRYPOINT ["/usr/local/bin/fastsync"]
