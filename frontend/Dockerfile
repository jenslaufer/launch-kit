FROM node:22-alpine AS builder
WORKDIR /build
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
ARG COMMIT=dev
ENV VITE_COMMIT=$COMMIT
RUN npm run build && printf '{"commit":"%s"}\n' "$COMMIT" > dist/version.json

FROM nginx:alpine
LABEL org.opencontainers.image.source="https://github.com/jenslaufer/launch-kit"
COPY --from=builder /build/dist /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
EXPOSE 3000
