-- A demo database for development and screenshots: every common column type, keys, a view, a materialized
-- view, a sequence, functions, a trigger, comments, and enough rows to exercise paging and estimates.
DROP SCHEMA IF EXISTS shop CASCADE;
DROP SCHEMA IF EXISTS audit CASCADE;
CREATE SCHEMA shop;
CREATE SCHEMA audit;

CREATE TYPE shop.order_status AS ENUM ('pending', 'paid', 'shipped', 'cancelled');

CREATE TABLE shop.customers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    external_id uuid NOT NULL DEFAULT gen_random_uuid(),
    name text NOT NULL,
    email text UNIQUE,
    active boolean NOT NULL DEFAULT true,
    tags text[] NOT NULL DEFAULT '{}',
    profile jsonb,
    signed_up timestamptz NOT NULL DEFAULT now(),
    notes text
);
COMMENT ON TABLE shop.customers IS 'People who bought something.';
COMMENT ON COLUMN shop.customers.notes IS 'Free-form, may be long.';

CREATE TABLE shop.products (
    id serial PRIMARY KEY,
    sku text NOT NULL UNIQUE,
    name text NOT NULL,
    price numeric(10, 2) NOT NULL CHECK (price >= 0),
    weight_grams integer,
    thumbnail bytea
);

CREATE TABLE shop.orders (
    id bigserial PRIMARY KEY,
    customer_id bigint NOT NULL REFERENCES shop.customers (id) ON DELETE CASCADE,
    status shop.order_status NOT NULL DEFAULT 'pending',
    placed_at timestamptz NOT NULL DEFAULT now(),
    total numeric(12, 2) NOT NULL DEFAULT 0,
    shipped_on date
);
CREATE INDEX orders_customer_idx ON shop.orders (customer_id, placed_at DESC);

CREATE TABLE shop.order_items (
    order_id bigint REFERENCES shop.orders (id) ON DELETE CASCADE,
    product_id integer REFERENCES shop.products (id),
    qty integer NOT NULL DEFAULT 1,
    PRIMARY KEY (order_id, product_id)
);

CREATE VIEW shop.customer_totals AS
SELECT c.id, c.name, count(o.id) AS orders, coalesce(sum(o.total), 0) AS spent
FROM shop.customers c
LEFT JOIN shop.orders o ON o.customer_id = c.id
GROUP BY c.id;

CREATE SEQUENCE shop.invoice_seq;

CREATE FUNCTION shop.order_total(order_id bigint) RETURNS numeric LANGUAGE sql STABLE AS $$
    SELECT coalesce(sum(p.price * i.qty), 0)
    FROM shop.order_items i JOIN shop.products p ON p.id = i.product_id
    WHERE i.order_id = order_total.order_id
$$;

CREATE FUNCTION shop.touch_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.placed_at = coalesce(NEW.placed_at, now());
    RETURN NEW;
END
$$;
CREATE TRIGGER orders_touch BEFORE INSERT ON shop.orders FOR EACH ROW EXECUTE FUNCTION shop.touch_order();

CREATE TABLE audit.events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at timestamptz NOT NULL DEFAULT now(),
    actor text,
    action text NOT NULL,
    payload json
);

INSERT INTO shop.customers (name, email, active, tags, profile, signed_up, notes)
SELECT 'Customer ' || i,
       'customer' || i || '@example.com',
       i % 7 <> 0,
       ARRAY['tier' || (i % 3), CASE WHEN i % 2 = 0 THEN 'newsletter' ELSE 'sms' END],
       jsonb_build_object('age', 20 + i % 50,
                          'address', jsonb_build_object('city', (ARRAY['Austin', 'Berlin', 'Tokyo', 'Lagos'])[1 + i % 4], 'zip', lpad((i * 37 % 99999)::text, 5, '0')),
                          'prefs', jsonb_build_array('email', 'dark-mode')),
       now() - (i || ' hours')::interval,
       CASE WHEN i % 5 = 0 THEN NULL
            WHEN i % 11 = 0 THEN repeat('A long note that keeps going so the cell has to truncate it and the viewer has to wrap it. ', 20)
            ELSE 'note ' || i END
FROM generate_series(1, 5000) AS i;

INSERT INTO shop.products (sku, name, price, weight_grams, thumbnail)
SELECT 'SKU-' || lpad(i::text, 4, '0'), 'Product ' || i, (i * 7 % 500) + 0.99, CASE WHEN i % 4 = 0 THEN NULL ELSE i * 13 END,
       CASE WHEN i % 3 = 0 THEN decode(md5(i::text), 'hex') END
FROM generate_series(1, 200) AS i;

INSERT INTO shop.orders (customer_id, status, placed_at, total, shipped_on)
SELECT 1 + (i * 7919) % 5000,
       (ARRAY['pending', 'paid', 'shipped', 'cancelled'])[1 + i % 4]::shop.order_status,
       now() - (i || ' minutes')::interval,
       (i * 31 % 1000) + 0.5,
       CASE WHEN i % 4 = 2 THEN current_date - (i % 30) END
FROM generate_series(1, 20000) AS i;

INSERT INTO shop.order_items (order_id, product_id, qty)
SELECT o.id, 1 + (o.id * k * 31) % 200, 1 + (o.id + k) % 5
FROM shop.orders o, generate_series(1, 3) AS k
ON CONFLICT DO NOTHING;

CREATE MATERIALIZED VIEW shop.daily_sales AS
SELECT placed_at::date AS day, count(*) AS orders, sum(total) AS total FROM shop.orders GROUP BY 1;

INSERT INTO audit.events (at, actor, action, payload)
SELECT now() - (i || ' seconds')::interval,
       CASE WHEN i % 10 = 0 THEN NULL ELSE 'user' || (i % 50) END,
       (ARRAY['login', 'logout', 'update', 'delete', 'export'])[1 + i % 5],
       json_build_object('ip', '10.0.' || (i % 255) || '.' || (i % 100), 'ok', i % 9 <> 0)
FROM generate_series(1, 300000) AS i;

ANALYZE;
