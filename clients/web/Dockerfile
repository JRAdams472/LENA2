# syntax=docker/dockerfile:1
# Build stage — pinned Node image used to compile the standalone output.
FROM node:26.13.1-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5 AS builder
WORKDIR /app

COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci

COPY . .
ARG NEXT_PUBLIC_API_BASE_URL="http://localhost"
ENV NEXT_PUBLIC_API_BASE_URL=$NEXT_PUBLIC_API_BASE_URL
ARG NEXT_PUBLIC_GOOGLE_CLIENT_ID
ENV NEXT_PUBLIC_GOOGLE_CLIENT_ID=$NEXT_PUBLIC_GOOGLE_CLIENT_ID
ARG NEXT_PUBLIC_APPLE_CLIENT_ID=""
ENV NEXT_PUBLIC_APPLE_CLIENT_ID=$NEXT_PUBLIC_APPLE_CLIENT_ID
ARG NEXT_PUBLIC_APPLE_REDIRECT_URI=""
ENV NEXT_PUBLIC_APPLE_REDIRECT_URI=$NEXT_PUBLIC_APPLE_REDIRECT_URI
ARG NEXT_PUBLIC_DISCORD_CLIENT_ID=""
ENV NEXT_PUBLIC_DISCORD_CLIENT_ID=$NEXT_PUBLIC_DISCORD_CLIENT_ID
ARG NEXT_PUBLIC_DISCORD_REDIRECT_URI=""
ENV NEXT_PUBLIC_DISCORD_REDIRECT_URI=$NEXT_PUBLIC_DISCORD_REDIRECT_URI
ARG NEXT_PUBLIC_MICROSOFT_CLIENT_ID=""
ENV NEXT_PUBLIC_MICROSOFT_CLIENT_ID=$NEXT_PUBLIC_MICROSOFT_CLIENT_ID
ARG NEXT_PUBLIC_MICROSOFT_TENANT=""
ENV NEXT_PUBLIC_MICROSOFT_TENANT=$NEXT_PUBLIC_MICROSOFT_TENANT
ARG NEXT_PUBLIC_MICROSOFT_REDIRECT_URI=""
ENV NEXT_PUBLIC_MICROSOFT_REDIRECT_URI=$NEXT_PUBLIC_MICROSOFT_REDIRECT_URI
ARG NEXT_PUBLIC_FACEBOOK_CLIENT_ID=""
ENV NEXT_PUBLIC_FACEBOOK_CLIENT_ID=$NEXT_PUBLIC_FACEBOOK_CLIENT_ID
ARG NEXT_PUBLIC_FACEBOOK_REDIRECT_URI=""
ENV NEXT_PUBLIC_FACEBOOK_REDIRECT_URI=$NEXT_PUBLIC_FACEBOOK_REDIRECT_URI
RUN if [ -z "$NEXT_PUBLIC_GOOGLE_CLIENT_ID" ] || [ "$NEXT_PUBLIC_GOOGLE_CLIENT_ID" = "__YOUR_GOOGLE_CLIENT_ID__" ] || [ "$NEXT_PUBLIC_GOOGLE_CLIENT_ID" = "dummy" ]; then \
        echo "ERROR: NEXT_PUBLIC_GOOGLE_CLIENT_ID build arg is required and cannot be the placeholder value."; \
        exit 1; \
    fi
RUN npm run build

# Debug stage — node alpine with a shell so `docker exec` works while
# testing. Selected explicitly via `target: debug` in
# docker-compose.debug.yml; never ship this target. It intentionally sits
# before the production runtime so an untargeted build cannot accidentally
# produce the debug image.
FROM node:26.13.1-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5 AS debug
WORKDIR /app

ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
ENV PORT=3000
ENV HOSTNAME="0.0.0.0"

COPY --from=builder /app/.next/standalone ./
COPY --from=builder /app/.next/static ./.next/static
COPY --from=builder /app/public ./public

USER node

EXPOSE 3000

CMD ["node", "server.js"]

# Runtime stage — distroless nodejs: no shell, npm, or OS tools for an
# attacker to pivot with. The image's entrypoint is node itself, and the
# :nonroot tag runs as uid 65532. This is the production target and
# intentionally the final stage.
FROM gcr.io/distroless/nodejs24-debian13:nonroot@sha256:205ca5a5517c7c6177471aa27774daa918e87e291796688877eded3b01e3f8b6 AS runner
WORKDIR /app

ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
ENV PORT=3000
ENV HOSTNAME="0.0.0.0"

COPY --from=builder /app/.next/standalone ./
COPY --from=builder /app/.next/static ./.next/static
COPY --from=builder /app/public ./public

EXPOSE 3000

CMD ["server.js"]
