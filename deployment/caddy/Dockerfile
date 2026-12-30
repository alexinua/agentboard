FROM node:22-alpine AS web-builder

WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY api/openapi.yaml /src/api/openapi.yaml
COPY web/ ./
RUN npm run gen:api && npm run build && cp /src/api/openapi.yaml /src/web/dist/openapi.yaml

FROM caddy:2.9-alpine

COPY deployment/caddy/Caddyfile /etc/caddy/Caddyfile
COPY --from=web-builder /src/web/dist /srv/web
