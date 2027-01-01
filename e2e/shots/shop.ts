// The demo of a query across databases: a shop that sells to schools and studios, its customers and orders in
// PostgreSQL and its invoices in MySQL, each in a database a scene makes and drops. Every value comes from a hash of a
// fixed key, every customer is invented, and every address is under example.edu or example.com.
import mysql from "mysql2/promise";
import type { Config } from "./config.ts";
import { asSuperuser, owner, POSTGRES } from "./demo.ts";

const SHOP = "acme_shop";
const BILLING = "acme_shop_billing";
const MYSQL = { host: "localhost", port: 3307, user: "root", password: "dbselect" };
// Billing's own login, which sees its one database.
const LOGIN = "acme_billing";

// The two, and two that are saved and not open: what stands in the sidebar.
export const shopConnections = (config: Config): Config => ({
  ...config,
  connections: [
    { name: "shop", engine: "postgresql", ...POSTGRES, database: SHOP },
    {
      name: "billing",
      engine: "mysql",
      host: MYSQL.host,
      port: MYSQL.port,
      database: BILLING,
      username: LOGIN,
      password: LOGIN,
    },
    ...config.connections.filter(({ name }) => ["acme-prod", "erp"].includes(name)),
  ],
});

const CUSTOMERS = 11_800;
const ORDERS = 42_000;

const SHOP_SQL = `
CREATE FUNCTION pg_temp.noise(key text) RETURNS double precision LANGUAGE sql IMMUTABLE AS $$
  SELECT ('x' || substr(md5(key), 1, 8))::bit(32)::bigint / 4294967296.0
$$;
CREATE FUNCTION pg_temp.pick(choices text[], at double precision) RETURNS text LANGUAGE sql IMMUTABLE AS $$
  SELECT choices[1 + floor(at * cardinality(choices))::int]
$$;
CREATE TABLE customers (
  id integer PRIMARY KEY,
  name text NOT NULL,
  email text NOT NULL,
  plan text NOT NULL,
  city text NOT NULL,
  joined_on date NOT NULL
);
WITH place AS (
  SELECT stem, kind, (kind IN ('College', 'Academy', 'Institute', 'High School')) AS school,
         row_number() OVER (ORDER BY md5(stem || kind)) AS id
  FROM unnest(ARRAY['Alderbrook', 'Ashgrove', 'Birchmere', 'Brackenhill', 'Bramblecote', 'Calderwick', 'Cedarholm', 'Cinderford',
                    'Copperline', 'Corvale', 'Dellwater', 'Drayfield', 'Edenvale', 'Elmstead', 'Fairmere', 'Fallowfield',
                    'Foxhollow', 'Glenhaven', 'Greywater', 'Halvern', 'Harrowgate', 'Hazelbury', 'Heronbrook', 'Hollisworth',
                    'Ivyholm', 'Kestrelmoor', 'Kingsmere', 'Larkstone', 'Lindenway', 'Maplestead', 'Marlowe', 'Merrivale',
                    'Mossgate', 'Northquay', 'Oakenshaw', 'Orchardside', 'Pebblebrook', 'Pennhaven', 'Pinecroft', 'Quillmere',
                    'Ravenmoor', 'Ridgewater', 'Rillbrook', 'Rookhaven', 'Rosemoor', 'Saltmarsh', 'Selkmoor', 'Silverholm',
                    'Stonewick', 'Tarnwick', 'Thornby', 'Tidefall', 'Umberfield', 'Vesperholm', 'Waterstead', 'Westmere',
                    'Whinfell', 'Willowholm', 'Wrenfield', 'Yarrowby']) AS stem,
       unnest(ARRAY['College', 'Academy', 'Institute', 'High School', 'Studio', 'Print Works', 'Ceramics', 'Gallery', 'Design',
                    'Bindery', 'Frames', 'Press', 'Textiles', 'Joinery', 'Pottery', 'Ink', 'Paper', 'Workshop', 'Makers', 'Prints']) AS kind
)
INSERT INTO customers
SELECT i, company, pg_temp.pick(ARRAY['accounts', 'orders', 'supplies', 'office'], pg_temp.noise('mailbox ' || i)) || '@' ||
         replace(lower(company), ' ', '-') || CASE WHEN school THEN '.example.edu' ELSE '.example.com' END,
       pg_temp.pick(ARRAY['free', 'free', 'solo', 'solo', 'team', 'team', 'school'], pg_temp.noise('plan ' || i)),
       pg_temp.pick(ARRAY['Leeds', 'Bristol', 'York', 'Norwich', 'Cardiff', 'Glasgow', 'Exeter', 'Lincoln'], pg_temp.noise('city ' || i)),
       date '2022-01-10' + (i / 7)
FROM (SELECT i, school, (ARRAY['', 'North ', 'Upper ', 'Little ', 'East ', 'Great ', 'South ', 'Lower ', 'West ', 'Old '])[1 + (i - 1) / 1200] || stem || ' ' || kind AS company
      FROM generate_series(1, ${CUSTOMERS}) i JOIN place ON place.id = 1 + (i - 1) % 1200) AS named;
CREATE TABLE orders (
  id integer PRIMARY KEY,
  order_no text NOT NULL UNIQUE,
  customer_id integer NOT NULL REFERENCES customers (id),
  status text NOT NULL,
  total numeric(10, 2) NOT NULL,
  placed_on date NOT NULL
);
INSERT INTO orders
SELECT i, 'SO-' || (60000 + i), 1 + floor(pg_temp.noise('customer ' || i) * ${CUSTOMERS})::int,
       CASE WHEN i > ${ORDERS} - 300 THEN 'open' WHEN pg_temp.noise('returned ' || i) < 0.03 THEN 'returned' ELSE 'shipped' END,
       round((18 + 640 * power(pg_temp.noise('total ' || i), 3))::numeric, 2),
       date '2026-10-31' - (${ORDERS} - i) / 60
FROM generate_series(1, ${ORDERS}) i;
CREATE INDEX orders_customer_id_idx ON orders (customer_id);
CREATE TABLE products (sku text PRIMARY KEY, name text NOT NULL, price numeric(8, 2) NOT NULL, in_stock integer NOT NULL);
INSERT INTO products
SELECT 'P-' || (1000 + row_number() OVER (ORDER BY md5(c || t))), c || ' ' || t,
       round((3 + 42 * pg_temp.noise(c || t))::numeric, 2), floor(900 * pg_temp.noise('stock ' || c || t))::int
FROM unnest(ARRAY['Cobalt', 'Ochre', 'Umber', 'Sage', 'Slate', 'Ivory']) AS c, unnest(ARRAY['ink 60 ml', 'paper A3', 'clay 5 kg', 'thread', 'glaze', 'card']) AS t;
CREATE TABLE order_lines (
  id bigint PRIMARY KEY,
  order_no text NOT NULL,
  sku text NOT NULL,
  quantity integer NOT NULL,
  price numeric(8, 2) NOT NULL,
  packed_on date NOT NULL
);
`;

// Seven years of lines: more rows than a query across connections reads without asking.
const LINES = `INSERT INTO order_lines
SELECT i, 'SO-' || (60001 + i % ${ORDERS}), 'P-' || (1001 + i % 36), 1 + i % 5, 4 + i % 40, date '2019-11-01' + (i / 500)::int
FROM generate_series(1, 1240000) i`;

const BILLING_SQL = [
  `CREATE TABLE invoices (
    id int PRIMARY KEY, customer_id int NOT NULL, order_no varchar(20) NOT NULL, amount decimal(10, 2) NOT NULL,
    paid tinyint(1) NOT NULL, issued_on date NOT NULL, KEY invoices_issued_on (issued_on))`,
  `INSERT INTO invoices
   WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ${ORDERS})
   SELECT i, 1 + FLOOR(CRC32(CONCAT('customer ', i)) / 4294967296 * ${CUSTOMERS}), CONCAT('SO-', 60000 + i),
     ROUND(18 + 640 * POW(CRC32(CONCAT('total ', i)) / 4294967296, 3), 2),
     IF(CRC32(CONCAT('paid ', i)) / 4294967296 < 0.94 - 0.5 * (i > ${ORDERS} - 3600), 1, 0),
     DATE_SUB('2026-10-31', INTERVAL (${ORDERS} - i) DIV 60 DAY) FROM n`,
  `CREATE TABLE payments (
    id int PRIMARY KEY, invoice_id int NOT NULL, method varchar(20) NOT NULL, amount decimal(10, 2) NOT NULL, received_on date NOT NULL,
    KEY payments_invoice_id (invoice_id))`,
  `INSERT INTO payments SELECT id, id, ELT(1 + id % 3, 'card', 'transfer', 'card'), amount, DATE_ADD(issued_on, INTERVAL 1 + id % 20 DAY) FROM invoices WHERE paid = 1`,
  `CREATE TABLE credit_notes (id int PRIMARY KEY, order_no varchar(20) NOT NULL, reason varchar(40) NOT NULL, amount decimal(10, 2) NOT NULL, issued_on date NOT NULL)`,
  `INSERT INTO credit_notes SELECT id, order_no, ELT(1 + id % 3, 'damaged in transit', 'wrong item', 'returned'), ROUND(amount / 2, 2), issued_on FROM invoices WHERE id % 97 = 0`,
  "ANALYZE TABLE invoices, payments, credit_notes",
  "ANALYZE TABLE invoices UPDATE HISTOGRAM ON customer_id WITH 1024 BUCKETS",
];

async function onMySQL(...statements: string[]) {
  const client = await mysql.createConnection(MYSQL);
  try {
    for (const statement of statements) await client.query(statement);
  } finally {
    await client.end();
  }
}

export async function onShop(...statements: string[]) {
  const client = owner(undefined, SHOP);
  await client.connect();
  try {
    for (const statement of statements) await client.query(statement);
  } finally {
    await client.end();
  }
}

/** openShop makes both databases, with the lines of every order where a scene reads them. */
export async function openShop(lines = false) {
  await closeShop();
  await asSuperuser("postgres", `CREATE DATABASE ${SHOP} OWNER ${POSTGRES.username}`);
  // The counters take a second to arrive, and a count read before them has the rows twice.
  await onShop(SHOP_SQL, ...(lines ? [LINES] : []), "SELECT pg_sleep(1.2)", "VACUUM ANALYZE");
  await onMySQL(
    `CREATE DATABASE ${BILLING}`,
    `CREATE USER ${LOGIN} IDENTIFIED BY '${LOGIN}'`,
    `GRANT ALL ON ${BILLING}.* TO ${LOGIN}`,
    `GRANT SELECT ON performance_schema.* TO ${LOGIN}`,
    `USE ${BILLING}`,
    "SET SESSION cte_max_recursion_depth = 100000",
    ...BILLING_SQL,
  );
}

export async function closeShop() {
  await asSuperuser("postgres", `DROP DATABASE IF EXISTS ${SHOP} WITH (FORCE)`);
  await onMySQL(`DROP DATABASE IF EXISTS ${BILLING}`, `DROP USER IF EXISTS ${LOGIN}`);
}
