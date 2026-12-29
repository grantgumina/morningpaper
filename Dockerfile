FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /morningpaper . && mkdir /issues

# Use alpine as the final stage to support Chromium for the archive.today browser hack
FROM alpine:latest
RUN apk add --no-cache \
    chromium \
    nss \
    freetype \
    harfbuzz \
    ca-certificates \
    ttf-freefont

# Explicitly tell Rod where to find the Chromium binary
ENV ROD_BROWSER_BIN=/usr/bin/chromium

COPY --from=build /morningpaper /morningpaper
COPY feeds.json /feeds.json
COPY --from=build /issues /issues

# Create a non-root user for security (matching the previous 65532)
RUN adduser -D -u 65532 appuser && \
    mkdir -p /issues && \
    chown -R 65532:65532 /issues
    
USER 65532
WORKDIR /
ENTRYPOINT ["/morningpaper"]
CMD ["-serve"]
