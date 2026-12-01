# syntax=docker/dockerfile:1

FROM golang:1.27.4-alpine AS builder

WORKDIR /src

COPY go.mod ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-status-api ./cmd/order-status-api

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/order-status-api /order-status-api

USER nonroot:nonroot
EXPOSE 8080

ENTRYPOINT ["/order-status-api"]
