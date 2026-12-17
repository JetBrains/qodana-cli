ARG CLANG="16"
ARG BASE_SUFFIX="latest"
FROM registry.jetbrains.team/p/sa/containers/qodana:cpp-base-$CLANG-$BASE_SUFFIX

ARG TARGETPLATFORM
ARG DEVICEID
ENV DEVICEID=$DEVICEID
COPY $TARGETPLATFORM $QODANA_DIST
RUN chmod +x $QODANA_DIST/bin/*.sh $QODANA_DIST/bin/qodana && \
    update-alternatives --install /usr/bin/java java $JAVA_HOME/bin/java 0 && \
    update-alternatives --install /usr/bin/javac javac $JAVA_HOME/bin/javac 0 && \
    update-alternatives --set java $JAVA_HOME/bin/java && \
    update-alternatives --set javac $JAVA_HOME/bin/javac && \
    chmod 777 /etc/passwd && \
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

# QD-16607: fail if a pip that comes with the IDE still trusts emSign ECC Root CA - G3 or AAA Certificate Services: a
# wheel, or a wheel in a zipapp such as virtualenv-py3.pyz or in the zipped standard library of a debugger's Python.
RUN python3 -I - "$QODANA_DIST" <<-"EOF"
import base64, hashlib, io, os, re, sys, zipfile

distrusted_roots = {
    "86a1ecba089c4a8d3bbe2734c612ba341d813e043cf9e8a862cd5c57a36bbe6b": "emSign ECC Root CA - G3",
    "d7a7a0fb5d7e2731d771e9484ebcdef71d5f0c3e0a2948782bc83ee0ea699ef4": "AAA Certificate Services",
}
pem = re.compile(rb"-----BEGIN CERTIFICATE-----(.+?)-----END CERTIFICATE-----", re.S)
found = []

def scan(name, archive):
    for member in archive.namelist():
        if member.endswith((".whl", ".pyz")):
            scan(f"{name}!{member}", zipfile.ZipFile(io.BytesIO(archive.read(member))))
        # The zipped standard library has malformed and encrypted test certificates, and no trust store
        elif member.endswith(".pem") and not name.endswith(".zip"):
            for body in pem.findall(archive.read(member)):
                root = distrusted_roots.get(hashlib.sha256(base64.b64decode(b"".join(body.split()))).hexdigest())
                if root:
                    found.append(f"{name}!{member}: {root}")

for folder, _, files in os.walk(sys.argv[1]):
    for file in files:
        if file.endswith((".whl", ".pyz", ".zip")):
            path = os.path.join(folder, file)
            with zipfile.ZipFile(path) as archive:
                scan(path, archive)
if found:
    sys.exit("Distrusted root CAs in a pip that comes with the IDE:\n" + "\n".join(found))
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

LABEL maintainer="qodana-support@jetbrains.com" description="Qodana for C/C++ (https://jb.gg/qodana-cpp)"

WORKDIR /data/project
ENTRYPOINT ["/opt/idea/bin/qodana"]