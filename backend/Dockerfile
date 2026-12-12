FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/alertengine .

# distroless/static ships CA certificates, which the Twelve Data HTTPS and WSS calls need.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/alertengine /alertengine
EXPOSE 8080
ENTRYPOINT ["/alertengine", "serve"]
