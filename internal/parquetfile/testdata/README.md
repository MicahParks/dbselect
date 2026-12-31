`kinds.parquet` is dbSelect's own: `go test ./internal/parquetfile -run TestKinds -update` writes it again.

`pyarrow.parquet`, from pyarrow 27.0.0, and `duckdb.parquet`, from DuckDB 2.0.1, hold the same made-up rows. `duckdb-types.parquet` holds a row of the types only DuckDB has.

The other `.parquet` files and the `.encrypted` ones come unchanged from [apache/parquet-testing](https://github.com/apache/parquet-testing), written by other tools than dbSelect. They are under the Apache License 2.0, which `LICENSE.txt` holds.
