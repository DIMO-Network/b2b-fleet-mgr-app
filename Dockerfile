FROM golang:1.27 AS build
## based on debian 11

WORKDIR /go/src/github.com/dimo-network/b2b-fleet-mgr-app/
COPY /api /go/src/github.com/dimo-network/b2b-fleet-mgr-app/
COPY /web /go/src/github.com/dimo-network/b2b-fleet-mgr-app/

ENV CGO_ENABLED=0
ENV GOOS=linux
ENV GOFLAGS=-mod=vendor

RUN apt-get clean && apt-get update
RUN curl -fsSL https://deb.nodesource.com/setup_21.x | bash -
RUN apt-get install -y nodejs
RUN go mod download
RUN go mod tidy
RUN go mod vendor
RUN make install
RUN npm install && npm run build

FROM gcr.io/distroless/static-debian13:nonroot AS package

LABEL maintainer="DIMO <hello@dimo.zone>"

WORKDIR /

COPY --from=build /go/src/github.com/dimo-network/b2b-fleet-mgr-app/target/bin/fleet-onboard-app .
COPY --from=build /go/src/github.com/dimo-network/b2b-fleet-mgr-app/dist /dist

USER nonroot:nonroot

EXPOSE 8080
EXPOSE 8888

CMD ["/fleet-onboard-app"]