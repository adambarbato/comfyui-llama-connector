FROM golang:1.22-alpine AS build

WORKDIR /src
COPY go.mod ./
COPY main.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/comfyui-llamaswap-connector .

FROM alpine:3.20

RUN apk add --no-cache ca-certificates \
    && adduser -D -H -s /sbin/nologin connector
COPY --from=build /out/comfyui-llamaswap-connector /usr/local/bin/comfyui-llamaswap-connector

USER connector
EXPOSE 8190
ENTRYPOINT ["/usr/local/bin/comfyui-llamaswap-connector"]
