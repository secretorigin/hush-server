FROM golang:1.25-alpine AS build
WORKDIR /src
COPY server/*.go server/go.mod server/go.sum ./
RUN CGO_ENABLED=0 go build -o /echo . && mkdir /data
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /data /data
COPY --from=build /echo /echo
USER 65532:65532
ENTRYPOINT ["/echo"]
