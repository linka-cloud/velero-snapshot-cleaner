FROM --platform=$BUILDPLATFORM golang:1.24 AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace

COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download

COPY ./cmd ./cmd
COPY ./controller.go ./controller.go

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -a -trimpath -ldflags='-s -w' -o velero-snapshot-cleaner ./cmd/velero-snapshot-cleaner

FROM scratch
WORKDIR /
COPY --from=builder /workspace/velero-snapshot-cleaner /usr/local/bin/velero-snapshot-cleaner
USER 65532:65532

ENTRYPOINT ["velero-snapshot-cleaner"]
