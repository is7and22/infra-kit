# 端到端測試用映像：endpoint-picker 與 fake-vllm 兩個執行檔。不給項目部署。
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/endpoint-picker ./cmd/endpoint-picker \
 && CGO_ENABLED=0 go build -o /out/fake-vllm ./cmd/fake-vllm

FROM alpine:3.22.2
COPY --from=build /out/ /usr/local/bin/
