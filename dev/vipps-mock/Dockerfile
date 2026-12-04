FROM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab

WORKDIR /app

COPY go.mod ./
COPY main.go ./

RUN go build -o vipps-mock .

EXPOSE 8090

CMD ["./vipps-mock"]
