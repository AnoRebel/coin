-- The validator profile indexes its own chain, so it gets its own database.
-- Postgres runs this only when it initializes an empty volume.
CREATE DATABASE arne_validator OWNER arne;
