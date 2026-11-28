# Ink Alibi runtime image for RivetPanel (container app).
# The static binary (web client embedded) is built beforehand by `make build`;
# this only wraps it. scripts/deploy.sh loads the image straight into the
# panel host's Docker, so nothing is published to a registry.
FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata
COPY server/bin/inkalibi /app
# CLIENT_IP_HEADER: RivetPanel's proxy overwrites X-Real-IP with the verified
# visitor address; no other forwarding header is trusted.
ENV PORT=8080 \
    DATA_DIR=/data \
    CLIENT_IP_HEADER=X-Real-IP \
    GOMEMLIMIT=180MiB \
    GOGC=50 \
    GOMAXPROCS=2
USER 65532:65532
EXPOSE 8080
STOPSIGNAL SIGTERM
ENTRYPOINT ["/app"]
