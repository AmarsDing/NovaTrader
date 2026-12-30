FROM alpine@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN mkdir -p /var/lib/quotes /etc/quotes && chown 65001:65001 /var/lib/quotes
COPY --chmod=0555 observer /observer
COPY --chmod=0444 universe.json /etc/quotes/universe.json
USER 65001:65001
ENV TZ=Asia/Shanghai GOMAXPROCS=2 GOMEMLIMIT=256MiB
ENTRYPOINT ["/observer"]
