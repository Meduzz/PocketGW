FROM alpine:latest
RUN apk update
ADD gw server
COPY config.yaml config.yaml
EXPOSE 7070