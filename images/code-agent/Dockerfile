# Cloud Agent shell, source search, network relay and C/C++ build tools.
FROM ubuntu:22.04

ENV DEBIAN_FRONTEND=noninteractive \
    TZ=UTC

ARG UBUNTU_MIRROR
RUN set -eux; \
    if [ -n "${UBUNTU_MIRROR:-}" ]; then \
      sed -i \
        -e "s|http://archive.ubuntu.com/ubuntu|${UBUNTU_MIRROR}|g" \
        -e "s|http://security.ubuntu.com/ubuntu|${UBUNTU_MIRROR}|g" \
        /etc/apt/sources.list; \
    fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends \
        build-essential \
        ca-certificates \
        curl \
        git \
        openssh-client \
        ripgrep \
        socat; \
    rm -rf /var/lib/apt/lists/*; \
    git --version; \
    ssh -V; \
    rg --version; \
    socat -V; \
    cc --version

WORKDIR /workspace
CMD ["sleep", "infinity"]
