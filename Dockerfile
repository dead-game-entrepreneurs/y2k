FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/y2k ./cmd/y2k

FROM scratch
COPY --from=build /out/y2k /y2k
COPY third_party/licenses/ /licenses/
USER 1000:1000
EXPOSE 3659/tcp 23658/udp
ENTRYPOINT ["/y2k"]
