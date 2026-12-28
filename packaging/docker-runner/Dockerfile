FROM debian:bookworm-slim
LABEL com.vaayne.dex.profile="base"
RUN apt-get update \
    && apt-get install -y --no-install-recommends bash ca-certificates git build-essential pkg-config python3 tini \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 10001 --create-home --shell /bin/bash dex
COPY dex-agent /usr/local/bin/dex-agent
COPY packaging/docker-runner/start.sh /usr/local/bin/dex-docker-runner
RUN chmod 0755 /usr/local/bin/dex-agent /usr/local/bin/dex-docker-runner
ENV HOME=/home/dex
USER 10001:10001
WORKDIR /home/dex
ENTRYPOINT ["/usr/local/bin/dex-docker-runner"]
