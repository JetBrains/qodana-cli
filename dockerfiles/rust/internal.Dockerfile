ARG BASE_SUFFIX="latest"
FROM registry.jetbrains.team/p/sa/containers/qodana:rust-base-$BASE_SUFFIX

ARG TARGETPLATFORM
ARG DEVICEID
ENV DEVICEID=$DEVICEID
COPY $TARGETPLATFORM $QODANA_DIST
RUN chmod +x $QODANA_DIST/bin/*.sh $QODANA_DIST/bin/qodana && \
    update-alternatives --install /usr/bin/java java $JAVA_HOME/bin/java 0 && \
    update-alternatives --install /usr/bin/javac javac $JAVA_HOME/bin/javac 0 && \
    update-alternatives --set java $JAVA_HOME/bin/java && \
    update-alternatives --set javac $JAVA_HOME/bin/javac && \
    rm -rf /var/cache/apt /var/lib/apt/ /tmp/*  && \
    apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends build-essential && \
    rm -rf /var/cache/apt /var/lib/apt/ /tmp/*

# Remove ensurepip, and with it the bundled pip wheel that trusts emSign ECC Root CA - G3 and AAA Certificate Services,
# from the Python of the debuggers that come with the IDE (QD-16607). The debuggers don't use it. The IDE drops it from
# LLDB since CPP-53072, but GDB still has it.
RUN bash <<-"EOF"
    set -euo pipefail
    mapfile -d '' zips < <(find "$QODANA_DIST" -path '*/lib/python3*.zip' -print0)
    (( ${#zips[@]} )) || exit 0
    missing=()
    for tool in zip unzip; do
        command -v "$tool" > /dev/null || missing+=("$tool")
    done
    if (( ${#missing[@]} )); then
        apt-get update
        apt-get install -y --no-install-recommends "${missing[@]}"
    fi
    for zip in "${zips[@]}"; do
        # Not `unzip | grep -q`: grep exits on the first match, and pipefail then fails the pipeline on unzip's SIGPIPE
        if grep -q '^ensurepip/' <<< "$(unzip -Z1 "$zip")"; then
            echo "Removing ensurepip from $zip"
            zip -qd "$zip" 'ensurepip/*'
        fi
        if grep -q '^ensurepip/' <<< "$(unzip -Z1 "$zip")"; then
            echo "$zip still has ensurepip"
            exit 1
        fi
    done
    if (( ${#missing[@]} )); then
        apt-get purge --auto-remove -y "${missing[@]}"
        rm -rf /var/lib/apt/lists/*
    fi
EOF

LABEL maintainer="qodana-support@jetbrains.com" description="Qodana for Rust (https://jb.gg/qodana-rust)"
WORKDIR /data/project
ENTRYPOINT ["/opt/idea/bin/qodana"]
