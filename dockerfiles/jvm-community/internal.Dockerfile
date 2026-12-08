ARG BASE_SUFFIX="latest"
FROM registry.jetbrains.team/p/sa/containers/qodana:jvm-community-base-$BASE_SUFFIX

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

# The IDE includes only JBR, so we need additional JDKs for projects with a Java 17 or 21 toolchain
ENV QODANA_CORETTO_SDK_17="/root/.jdks/corretto-17" QODANA_CORETTO_SDK_21="/root/.jdks/corretto-21"
COPY --chmod=777 --from=amazoncorretto:17.0.21 /usr/lib/jvm/java-17-amazon-corretto $QODANA_CORETTO_SDK_17
COPY --chmod=777 --from=amazoncorretto:21.0.13 /usr/lib/jvm/java-21-amazon-corretto $QODANA_CORETTO_SDK_21
# Both JDKs link lib/security/cacerts to the Amazon Linux trust store, which is not part of the JDK directories
COPY --from=amazoncorretto:17.0.21 /etc/pki/ca-trust/extracted/java/cacerts /etc/pki/java/cacerts
RUN chmod 777 "$HOME/.jdks/" "$QODANA_CORETTO_SDK_17" "$QODANA_CORETTO_SDK_21" && \
    distrusted_roots='SHA256: (86:A1:EC:BA:08:9C:4A:8D:3B:BE:27:34:C6:12:BA:34:1D:81:3E:04:3C:F9:E8:A8:62:CD:5C:57:A3:6B:BE:6B|D7:A7:A0:FB:5D:7E:27:31:D7:71:E9:48:4E:BC:DE:F7:1D:5F:0C:3E:0A:29:48:78:2B:C8:3E:E0:EA:69:9E:F4)$' && \
    for jdk in "$QODANA_CORETTO_SDK_17" "$QODANA_CORETTO_SDK_21"; do \
      certs=$("$jdk/bin/keytool" -list -v -cacerts -storepass changeit) && printf '%s\n' "$certs" | grep -q 'Alias name' || { echo "$jdk has no readable cacerts: $certs" >&2; exit 1; }; \
      if printf '%s\n' "$certs" | grep -qE "$distrusted_roots"; then echo "$jdk trusts a distrusted root CA (QD-16607)" >&2; exit 1; fi; \
    done

LABEL maintainer="qodana-support@jetbrains.com" description="Qodana Community for JVM (https://jb.gg/qodana-jvm-community)"
WORKDIR /data/project
ENTRYPOINT ["/opt/idea/bin/qodana"]
