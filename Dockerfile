FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /morningpaper . && mkdir /issues

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /morningpaper /morningpaper
COPY feeds.json /feeds.json
COPY --from=build --chown=65532:65532 /issues /issues
USER 65532
WORKDIR /
ENTRYPOINT ["/morningpaper"]
CMD ["-serve"]
