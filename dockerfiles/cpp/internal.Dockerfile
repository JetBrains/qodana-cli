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

# QD-16607: fail if a pip bundled with the IDE, as a wheel or as a wheel in a zipapp such as virtualenv-py3.pyz, still
# trusts emSign ECC Root CA - G3 or AAA Certificate Services. The IDE removes them since PY-94501.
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
        elif member.endswith(".pem"):
            for body in pem.findall(archive.read(member)):
                root = distrusted_roots.get(hashlib.sha256(base64.b64decode(b"".join(body.split()))).hexdigest())
                if root:
                    found.append(f"{name}!{member}: {root}")

for folder, _, files in os.walk(sys.argv[1]):
    for file in files:
        if file.endswith((".whl", ".pyz")):
            path = os.path.join(folder, file)
            with zipfile.ZipFile(path) as archive:
                scan(path, archive)
if found:
    sys.exit("Distrusted root CAs in the IDE distribution, use a build with PY-94501:\n" + "\n".join(found))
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