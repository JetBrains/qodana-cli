ARG BASE_SUFFIX="latest"
FROM registry.jetbrains.team/p/sa/containers/qodana:dotnet-base-$BASE_SUFFIX

ARG TARGETPLATFORM
ARG DEVICEID
ENV DEVICEID=$DEVICEID
COPY $TARGETPLATFORM $QODANA_DIST
RUN chmod +x $QODANA_DIST/bin/*.sh $QODANA_DIST/bin/qodana && \
    update-alternatives --install /usr/bin/java java $JAVA_HOME/bin/java 0 && \
    update-alternatives --install /usr/bin/javac javac $JAVA_HOME/bin/javac 0 && \
    update-alternatives --set java $JAVA_HOME/bin/java && \
    update-alternatives --set javac $JAVA_HOME/bin/javac && \
    rm -rf /var/cache/apt /var/lib/apt/ /tmp/*

# Remove the distrusted roots from the NuGet trust lists of the .NET SDK that comes with ReSharperHost, as the base image
# does for $DOTNET_ROOT (QD-16607), and fail if a trust list in $DOTNET_ROOT still has one. Drop the removal once the
# bundled SDK has the fix of https://github.com/dotnet/sdk/issues/56914 (10.0.405 and later).
RUN bash <<-"EOF"
    set -euo pipefail
    # emSign ECC Root CA - G3, AAA Certificate Services, emSign Root CS CA - G3
    distrusted_roots=" 86a1ecba089c4a8d3bbe2734c612ba341d813e043cf9e8a862cd5c57a36bbe6b d7a7a0fb5d7e2731d771e9484ebcdef71d5f0c3e0a2948782bc83ee0ea699ef4 f2edaaff3d9b701fb4d14c9f285f8c0bad90fc3bcc1fa07d47f4718edaba34a5 "
    left=0
    while IFS= read -r -d '' pem; do
        if ! grep -q -- '-----BEGIN CERTIFICATE-----' "$pem"; then
            echo "No PEM certificates in $pem, the trust list format has changed"
            exit 1
        fi
        # One part per certificate; some SDKs ship these files with CRLF line endings
        parts=$(mktemp -d)
        removed=0
        csplit --quiet --elide-empty-files --prefix "$parts/" --suffix-format '%05d' "$pem" '/-----BEGIN CERTIFICATE-----/' '{*}'
        for part in "$parts"/*; do
            fingerprint=$(tr -d '\r' < "$part" | sed -n '/-----BEGIN/,/-----END/{//!p}' | base64 -d | sha256sum | cut -d ' ' -f1)
            if [[ "$distrusted_roots" == *" $fingerprint "* ]]; then
                if [[ "$pem" == "$QODANA_DIST"/* ]]; then
                    echo "Removing $fingerprint from $pem"
                    rm "$part"
                    removed=1
                else
                    echo "$pem trusts $fingerprint, the base image must remove it"
                    left=1
                fi
            fi
        done
        if (( removed )); then
            cat "$parts"/* > "$pem"
        fi
        rm -r "$parts"
    done < <(find "$QODANA_DIST" "$DOTNET_ROOT" -path '*/trustedroots/*.pem' -print0)
    exit "$left"
EOF

ARG PRIVILEGED="true"
RUN if [ "$PRIVILEGED" = "true" ]; then \
        apt-get update && \
        apt-get install -y sudo && \
        DEBIAN_FRONTEND=noninteractive pam-auth-update --force && \
        useradd -m -u 1001 -U qodana && \
        passwd -d qodana && \
        echo 'qodana ALL=(ALL) NOPASSWD:ALL' >> /etc/sudoers && \
        chmod 777 /etc/passwd && \
        rm -rf /var/cache/apt /var/lib/apt/ /tmp/*; \
    else \
        echo "Skipping privileged commands because PRIVILEGED is not set to true."; \
    fi

LABEL maintainer="qodana-support@jetbrains.com" description="Qodana for .NET (https://jb.gg/qodana-dotnet)"
WORKDIR /data/project
ENTRYPOINT ["/opt/idea/bin/qodana"]
