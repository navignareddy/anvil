FROM golang:1.27-alpine AS wasm
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/public/anvil.wasm ./cmd/wasm \
 && cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/public/

FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY --from=wasm /src/web /src/web
COPY results /src/results
RUN npm run build

FROM wasm AS build
COPY --from=web /src/web/dist web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /anvil ./cmd/anvil

FROM alpine:3.22
RUN adduser -D anvil && mkdir /data && chown anvil /data
COPY --from=build /anvil /usr/local/bin/anvil
USER anvil
VOLUME /data
ENTRYPOINT ["anvil"]
