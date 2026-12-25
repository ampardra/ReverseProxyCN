FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod .
COPY proxy/ ./proxy/
RUN CGO_ENABLED=0 go build -o /proxy ./proxy

FROM alpine:3.22 AS proxy
WORKDIR /app
COPY --from=build /proxy /app/proxy
ENTRYPOINT ["/app/proxy"]

FROM node:22-alpine AS web
WORKDIR /app
COPY lab/web.js .
USER node
CMD ["node", "web.js"]

FROM alpine:3.22 AS client
RUN apk add --no-cache curl openssh-client
CMD ["sleep", "infinity"]

FROM alpine:3.22 AS ssh-server
RUN apk add --no-cache openssh-server openssh-keygen && adduser -D user && passwd -u user
COPY lab/sshd.sh /usr/local/bin/
CMD ["sh", "/usr/local/bin/sshd.sh"]
