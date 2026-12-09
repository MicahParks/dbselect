# sqlite3, the SQLite shell, for dev/tools/sqlite3: no compose service carries it.
FROM alpine:3.24
RUN apk add --no-cache sqlite
ENTRYPOINT ["sqlite3"]
