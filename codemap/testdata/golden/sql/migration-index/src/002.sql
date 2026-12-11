CREATE INDEX orders_user ON orders (user_id);
CREATE UNIQUE INDEX users_email ON users (lower(email));
