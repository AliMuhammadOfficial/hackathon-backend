FROM node:26-alpine AS build
WORKDIR /app
# Node 25 and later ship without corepack, so pnpm is installed directly.
RUN npm install -g pnpm@12.26.0
COPY package.json pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY . .
RUN pnpm build

FROM caddy:2-alpine
COPY Caddyfile /etc/caddy/Caddyfile
COPY --from=build /app/dist /srv
