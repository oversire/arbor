-- the first schema
CREATE TABLE users (
  id bigint PRIMARY KEY,
  email text NOT NULL
);

CREATE TABLE orders (
  id bigint,
  user_id bigint NOT NULL,
  total numeric,
  PRIMARY KEY (id)
);
