# ╔═════════════════════════════════════════════════════╗
# ║                       SETUP                         ║
# ╚═════════════════════════════════════════════════════╝
  # GLOBAL
  ARG APP_UID=1000 \
      APP_GID=1000 \
      APP_GO_VERSION=0.0 \
      BUILD_SRC=11notes/go-localhealth.git \
      BUILD_ROOT=/go/go-localhealth
  ARG BUILD_BIN=${BUILD_ROOT}/localhealth


# ╔═════════════════════════════════════════════════════╗
# ║                       BUILD                         ║
# ╚═════════════════════════════════════════════════════╝
  # :: CMD-SOCKET
  FROM 11notes/go:${APP_GO_VERSION} AS build
  ARG APP_VERSION \
      APP_GO_VERSION \
      BUILD_SRC \
      BUILD_ROOT \
      BUILD_BIN

  RUN set -ex; \
    eleven git clone ${BUILD_SRC};

  RUN set -ex; \
    cd ${BUILD_ROOT}; \
    go mod edit -go=${APP_GO_VERSION}; \
    eleven go build ${BUILD_BIN} main.go; \
    go version -m /usr/local/bin/localhealth | head -1 | grep -q "go${APP_GO_VERSION}" || { echo "::error::localhealth built with $(go version -m /usr/local/bin/localhealth | head -1)"; exit 1; }


  RUN set -ex; \
    eleven distroless ${BUILD_BIN};


# ╔═════════════════════════════════════════════════════╗
# ║                       IMAGE                         ║
# ╚═════════════════════════════════════════════════════╝
  # :: HEADER
  FROM scratch

  # :: default arguments
    ARG TARGETPLATFORM \
        TARGETOS \
        TARGETARCH \
        TARGETVARIANT \
        APP_IMAGE \
        APP_NAME \
        APP_VERSION \
        APP_ROOT \
        APP_UID \
        APP_GID \
        APP_NO_CACHE

  # :: default environment
    ENV APP_IMAGE=${APP_IMAGE} \
        APP_NAME=${APP_NAME} \
        APP_VERSION=${APP_VERSION} \
        APP_ROOT=${APP_ROOT}

  # :: multi-stage
    COPY --from=build ${APP_ROOT}/ /

# :: EXECUTE
  USER ${APP_UID}:${APP_GID}
  ENTRYPOINT ["/usr/local/bin/localhealth"]