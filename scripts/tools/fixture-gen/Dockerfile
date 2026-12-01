FROM node:24.22.1-alpine
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts
COPY send_ethereum_message.mts wait_for_finality.mts generate_fixture.mts ./
RUN mkdir -p /app/testdata
