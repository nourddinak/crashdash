# ---- build ----
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=docker
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /crashdash .

# ---- run ----
FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata wget && adduser -D -H -u 10001 crashdash \
 && mkdir -p /app/data && chown crashdash:crashdash /app/data
COPY --from=build /crashdash /usr/local/bin/crashdash
ENV HOST=0.0.0.0 PORT=3000 DATA_DIR=/app/data TRUST_PROXY=uniquelocal
WORKDIR /app/data
USER crashdash
EXPOSE 3000
VOLUME ["/app/data"]
HEALTHCHECK --interval=30s --timeout=5s CMD wget -qO- http://127.0.0.1:3000/healthz >/dev/null || exit 1
ENTRYPOINT ["crashdash"]
CMD ["serve"]
