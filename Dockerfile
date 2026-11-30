FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /exposure-xray .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /exposure-xray /usr/local/bin/exposure-xray
WORKDIR /app
ENV XRAY_DATA_DIR=/app/data
VOLUME ["/app/data"]
EXPOSE 8096
ENTRYPOINT ["exposure-xray"]
CMD ["serve"]
