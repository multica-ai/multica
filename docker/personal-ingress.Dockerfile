FROM golang:1.27.4-alpine AS build
COPY docker/personal-ingress.go /src/main.go
RUN CGO_ENABLED=0 go build -o /ingress /src/main.go
FROM scratch
COPY --from=build /ingress /ingress
USER 65534:65534
ENTRYPOINT ["/ingress"]
