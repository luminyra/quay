# The console as an nginx image. QUAY_CONTROL names the control plane it
# calls; unset, it calls its own origin. QUAY_WARD is the origin of the
# ward that signs users in, for the CSP. Build from this directory:
#
#	docker build -t quay-console .
#	docker run -p 8081:80 -e QUAY_CONTROL=https://control.example.com -e QUAY_WARD=https://auth.example.com quay-console
FROM node:24-alpine AS build
WORKDIR /src
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY patches ./patches
RUN pnpm install --frozen-lockfile
COPY . .
RUN pnpm build

FROM nginx:1.29-alpine
COPY deploy/nginx.conf.template /etc/nginx/templates/default.conf.template
COPY deploy/config.sh /docker-entrypoint.d/40-quay-config.sh
COPY --from=build /src/dist /usr/share/nginx/html
ENV QUAY_CONTROL="" QUAY_WARD=""
