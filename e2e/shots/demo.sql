-- The demo the site's screenshots are taken of (just shots): the database of Acme Inc's uptime-monitoring product,
-- two years of it, 2024-11-01 to 2026-10-31. Every value comes from pg_temp.noise, an md5 of a fixed key, so a reload
-- draws the same pictures. Every company and person is invented, and every host is under example.com.
BEGIN;

SET LOCAL timezone = 'UTC';

CREATE FUNCTION pg_temp.noise(key text) RETURNS double precision LANGUAGE sql IMMUTABLE AS $$
    SELECT ('x' || substr(md5(key), 1, 8))::bit(32)::bigint / 4294967296.0
$$;

CREATE FUNCTION pg_temp.part(hash text, nth integer) RETURNS double precision LANGUAGE sql IMMUTABLE AS $$
    SELECT ('x' || substr(hash, 6 * nth - 5, 6))::bit(24)::integer / 16777216.0::double precision
$$;

CREATE FUNCTION pg_temp.pick(choices text[], at double precision) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT choices[1 + floor(at * cardinality(choices))::int]
$$;

-- The product is the whole database: no empty public schema in the catalog, and a name needs no schema in a query.
DROP SCHEMA public;
CREATE SCHEMA app;
CREATE SCHEMA billing;
ALTER DATABASE acme SET search_path = app, billing;
ALTER DATABASE acme SET timezone = 'UTC';
SET LOCAL search_path = app, billing;

CREATE TYPE app.user_role AS ENUM ('owner', 'admin', 'member', 'viewer', 'billing');
CREATE TYPE app.monitor_kind AS ENUM ('http', 'tcp', 'ping', 'cron');
CREATE TYPE app.severity AS ENUM ('minor', 'major', 'critical');
CREATE TYPE app.alert_channel AS ENUM ('email', 'sms', 'slack', 'pagerduty', 'webhook');
CREATE TYPE billing.billing_interval AS ENUM ('month', 'year');
CREATE TYPE billing.subscription_status AS ENUM ('trialing', 'active', 'past_due', 'canceled');
CREATE TYPE billing.invoice_status AS ENUM ('draft', 'open', 'paid', 'overdue', 'void');
CREATE TYPE billing.payment_method AS ENUM ('card', 'ach', 'sepa_debit', 'wire');
CREATE TYPE billing.payment_status AS ENUM ('succeeded', 'failed', 'refunded');

CREATE TABLE app.regions (
    code text PRIMARY KEY,
    city text NOT NULL,
    continent text NOT NULL
);
COMMENT ON TABLE app.regions IS 'Where checks run from.';

CREATE TABLE app.accounts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    slug text NOT NULL UNIQUE,
    country char(2) NOT NULL,
    billing_email text NOT NULL,
    status_page_host text,
    created_at timestamptz NOT NULL DEFAULT now(),
    churned_at timestamptz,
    CONSTRAINT accounts_churned_after_created CHECK (churned_at > created_at)
);
COMMENT ON TABLE app.accounts IS 'A customer: one company, its people, and what it monitors.';
COMMENT ON COLUMN app.accounts.churned_at IS 'When the account canceled; NULL while it is a customer.';

CREATE TABLE app.users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES app.accounts (id) ON DELETE CASCADE,
    email text NOT NULL UNIQUE,
    name text NOT NULL,
    role app.user_role NOT NULL DEFAULT 'member',
    last_seen_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE app.users IS 'A person who signs in to an account.';

CREATE TABLE app.monitors (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES app.accounts (id) ON DELETE CASCADE,
    name text NOT NULL,
    url text NOT NULL,
    kind app.monitor_kind NOT NULL DEFAULT 'http',
    region text NOT NULL REFERENCES app.regions (code),
    interval_seconds integer NOT NULL DEFAULT 60 CHECK (interval_seconds >= 30),
    paused boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, name)
);
COMMENT ON TABLE app.monitors IS 'An endpoint, port, host, or scheduled job an account watches.';
COMMENT ON COLUMN app.monitors.interval_seconds IS 'Seconds between checks; for a cron monitor, between expected runs.';

CREATE TABLE app.check_rollups (
    monitor_id bigint NOT NULL,
    day date NOT NULL,
    region text NOT NULL,
    checks integer NOT NULL,
    failures integer NOT NULL DEFAULT 0,
    p50_ms integer,
    p95_ms integer
);
COMMENT ON TABLE app.check_rollups IS 'One row per monitor per day, kept for 90 days. A cron monitor has no latency.';

CREATE TABLE app.incidents (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    monitor_id bigint NOT NULL REFERENCES app.monitors (id) ON DELETE CASCADE,
    severity app.severity NOT NULL,
    cause text NOT NULL,
    started_at timestamptz NOT NULL,
    resolved_at timestamptz,
    CONSTRAINT incidents_resolved_after_started CHECK (resolved_at > started_at)
);
COMMENT ON TABLE app.incidents IS 'A stretch of failed checks on one monitor; open while resolved_at is NULL.';

CREATE TABLE app.alerts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    incident_id bigint NOT NULL REFERENCES app.incidents (id) ON DELETE CASCADE,
    channel app.alert_channel NOT NULL,
    sent_at timestamptz NOT NULL,
    acknowledged_at timestamptz,
    acknowledged_by bigint REFERENCES app.users (id) ON DELETE SET NULL
);
COMMENT ON TABLE app.alerts IS 'A notification sent for an incident, and who acknowledged it.';

CREATE TABLE app.api_keys (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES app.accounts (id) ON DELETE CASCADE,
    name text NOT NULL,
    prefix text NOT NULL UNIQUE,
    scopes text[] NOT NULL DEFAULT '{}',
    created_by bigint REFERENCES app.users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at timestamptz
);
COMMENT ON TABLE app.api_keys IS 'An API key by its visible prefix; the secret is never stored.';

CREATE TABLE app.events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES app.accounts (id) ON DELETE CASCADE,
    user_id bigint REFERENCES app.users (id) ON DELETE SET NULL,
    name text NOT NULL,
    properties jsonb NOT NULL DEFAULT '{}',
    occurred_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE app.events IS 'Product analytics: what happened in an account, with its details as JSON.';

CREATE TABLE billing.plans (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code text NOT NULL UNIQUE,
    name text NOT NULL,
    price_cents integer NOT NULL CHECK (price_cents >= 0),
    "interval" billing.billing_interval NOT NULL DEFAULT 'month',
    monitor_limit integer,
    seats_included integer NOT NULL,
    extra_seat_cents integer NOT NULL DEFAULT 0
);
COMMENT ON TABLE billing.plans IS 'What is sold. A NULL monitor_limit is unlimited.';

-- An account with a subscription or an invoice is never deleted: their keys take no action, so the database
-- refuses the delete and the app offers its cascade preview.
CREATE TABLE billing.subscriptions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES app.accounts (id),
    plan_id integer NOT NULL REFERENCES billing.plans (id),
    status billing.subscription_status NOT NULL,
    seats integer NOT NULL DEFAULT 1 CHECK (seats > 0),
    mrr_cents integer NOT NULL DEFAULT 0,
    started_at timestamptz NOT NULL,
    canceled_at timestamptz
);
COMMENT ON TABLE billing.subscriptions IS 'An account on a plan from started_at until canceled_at. An upgrade cancels one and starts the next.';
COMMENT ON COLUMN billing.subscriptions.mrr_cents IS 'Monthly recurring revenue: a yearly plan counts a twelfth.';

CREATE SEQUENCE billing.invoice_number_seq;

CREATE FUNCTION billing.next_invoice_number() RETURNS text LANGUAGE sql AS $$
    SELECT 'INV-' || lpad(nextval('billing.invoice_number_seq')::text, 6, '0')
$$;

CREATE TABLE billing.invoices (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint NOT NULL REFERENCES app.accounts (id),
    subscription_id bigint NOT NULL REFERENCES billing.subscriptions (id),
    number text NOT NULL UNIQUE DEFAULT billing.next_invoice_number(),
    amount_cents integer NOT NULL,
    status billing.invoice_status NOT NULL DEFAULT 'draft',
    issued_at timestamptz NOT NULL,
    due_at timestamptz NOT NULL,
    paid_at timestamptz
);
COMMENT ON TABLE billing.invoices IS 'A bill for one period of a subscription. Kept when an account leaves.';

CREATE TABLE billing.payments (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    invoice_id bigint NOT NULL REFERENCES billing.invoices (id) ON DELETE CASCADE,
    method billing.payment_method NOT NULL,
    amount_cents integer NOT NULL,
    status billing.payment_status NOT NULL,
    failure_reason text,
    processed_at timestamptz NOT NULL
);
COMMENT ON TABLE billing.payments IS 'An attempt to collect an invoice.';

INSERT INTO app.regions VALUES
    ('us-east', 'Ashburn', 'North America'),
    ('us-west', 'Portland', 'North America'),
    ('eu-west', 'Dublin', 'Europe'),
    ('eu-central', 'Frankfurt', 'Europe'),
    ('ap-south', 'Mumbai', 'Asia'),
    ('ap-northeast', 'Tokyo', 'Asia');

INSERT INTO billing.plans (code, name, price_cents, "interval", monitor_limit, seats_included, extra_seat_cents) VALUES
    ('free', 'Free', 0, 'month', 5, 1, 0),
    ('starter', 'Starter', 2900, 'month', 20, 3, 0),
    ('team', 'Team', 9900, 'month', 100, 5, 1000),
    ('business', 'Business', 29900, 'month', 500, 20, 1500),
    ('enterprise', 'Enterprise', 1188000, 'year', NULL, 50, 1000);

-- A day's signups: growth across the two years, the month's season, quiet weekends and holidays, a launch week in
-- March 2026, and a little noise.
CREATE TEMP TABLE days ON COMMIT DROP AS
SELECT d::date AS day, d::date - date '2024-11-01' AS n
FROM generate_series(timestamp '2024-11-01', timestamp '2026-10-31', interval '1 day') AS d;

CREATE TEMP TABLE signups ON COMMIT DROP AS
SELECT day, n, floor(rate)::int + (pg_temp.noise('signup part ' || n) < rate - floor(rate))::int AS accounts
FROM days,
     LATERAL (SELECT (1.5 + 2.7 * n / 729.0)
                     * (ARRAY[1.20, 1.10, 1.10, 1.00, 0.95, 0.90, 0.78, 0.72, 1.15, 1.20, 1.05, 0.95])[extract(month FROM day)::int]
                     * CASE WHEN extract(isodow FROM day) >= 6 THEN 0.35 ELSE 1.26 END
                     * CASE WHEN to_char(day, 'MMDD') >= '1220' OR to_char(day, 'MMDD') <= '0102' THEN 0.35 ELSE 1 END
                     * CASE WHEN day BETWEEN date '2026-03-09' AND date '2026-03-15' THEN 2.4 ELSE 1 END
                     * (0.7 + 0.6 * pg_temp.noise('signup rate ' || n)) AS rate) AS r;

CREATE TEMP TABLE companies ON COMMIT DROP AS
SELECT row_number() OVER (ORDER BY pg_temp.noise('company ' || stem || sector)) + 1 AS id, stem || ' ' || sector AS name
FROM unnest(ARRAY['Hartwell', 'Marlowe', 'Brindle', 'Wrenfield', 'Ashgrove', 'Quillmere', 'Vantridge', 'Orrinstead',
                  'Halvern', 'Dunmore', 'Embercrest', 'Pellworth', 'Rookhaven', 'Sablefield', 'Thornby', 'Corvale',
                  'Lundmark', 'Myrton', 'Osterholm', 'Rillbrook', 'Tarnwick', 'Alderbrook', 'Birchmere', 'Cinderford',
                  'Fallowfield', 'Garnstone', 'Hollisworth', 'Isenholm', 'Kellmoor', 'Lornridge', 'Morrowvale',
                  'Nettlecombe', 'Pennhaven', 'Quincestead', 'Selkmoor', 'Umberfield', 'Vesperholm', 'Yarrowby',
                  'Calderwick', 'Larkstone', 'Mossgate', 'Oakenshaw', 'Tessaly', 'Foxhollow', 'Greywater',
                  'Kestrelmoor', 'Bramblecote', 'Cobaltmere', 'Drayfield', 'Elmstead', 'Farrowdale', 'Glenhaven',
                  'Harrowgate', 'Inchmoor', 'Kingsmere', 'Lowenthal', 'Merrivale', 'Northquay', 'Orchardside',
                  'Pinecroft', 'Quayside', 'Ravenmoor', 'Saltmarsh', 'Westmere', 'Yewbank', 'Brackenhill',
                  'Copperline', 'Heronbrook', 'Ironbridge', 'Kittiwake', 'Stonewick', 'Tidefall', 'Hazelbury',
                  'Lindenway', 'Marrowstone', 'Swiftwater', 'Whinfell', 'Skerryvore', 'Aldermoor', 'Bexhollow',
                  'Arlowick', 'Barrowmere', 'Bellhaven', 'Briarstead', 'Carrowmoor', 'Cedarholm', 'Cragside',
                  'Dawnridge', 'Dellwater', 'Dunholm', 'Edenvale', 'Elderwick', 'Fairmere', 'Farholt', 'Fenwater',
                  'Flintcombe', 'Glasswing', 'Hawkstead', 'Highmoor', 'Hollowbrook', 'Ivyholm', 'Kelderwick',
                  'Kinlochan', 'Lakemont', 'Lanternside', 'Longacre', 'Maplestead', 'Marshgate', 'Millrace',
                  'Mossvale', 'Netherby', 'Oakmere', 'Otterbourne', 'Pebblebrook', 'Plumstead', 'Rainford',
                  'Ridgewater', 'Rosemoor', 'Rushmere', 'Sandholm', 'Seacombe', 'Silverholm', 'Sundew', 'Tealby',
                  'Thornholm', 'Tollgate', 'Waterstead', 'Whitmoor', 'Wildmere', 'Willowholm', 'Wolcott', 'Zennor',
                  'Addlestone', 'Burnwick', 'Coldharbour', 'Deepdene', 'Eskdale', 'Finchley Row', 'Gorsefield',
                  'Hethersett', 'Ingleby', 'Kelso Park']) AS stem,
     unnest(ARRAY['Freight', 'Robotics', 'Labs', 'Health', 'Logistics', 'Analytics', 'Studios', 'Foods', 'Energy',
                  'Systems', 'Media', 'Travel', 'Outfitters', 'Biotech', 'Software', 'Cloud', 'Payments', 'Mobility',
                  'Games', 'Learning', 'Retail', 'Hotels', 'Telecom', 'Security', 'Motors', 'Aerospace', 'Works',
                  'Supply', 'Networks', 'Digital', 'Interactive', 'Devices', 'Marine', 'Coffee', 'Books', 'Cycles',
                  'Dental', 'Fitness', 'Aviation', 'Instruments', 'Group', 'Technologies', 'Solutions',
                  'Industries', 'Research', 'Brewing', 'Farms', 'Apparel', 'Furniture', 'Optics', 'Semiconductors',
                  'Shipping', 'Rail', 'Staffing', 'Legal', 'Realty', 'Events', 'Music', 'Pictures', 'Press',
                  'Tutoring', 'Veterinary', 'Pharmacy']) AS sector
WHERE stem || ' ' || sector <> 'Hartwell Freight'
UNION ALL
SELECT 1, 'Hartwell Freight';

-- An account: its plan when it signed up, which later signups pick higher, Enterprise on sale from 2025-06-02;
-- whether it moved up a plan; whether and when it left, which cheaper plans do sooner; and whether its payments are
-- failing now. The first, Hartwell Freight, is the one a picture can follow: British, on Team and then Business,
-- never gone, six people, fourteen monitors named below, eleven of them in eu-west.
CREATE TEMP TABLE a ON COMMIT DROP AS
SELECT id, name, slug, country, home, created_at, started, grown, upgraded_at, churned_at,
       churned_at IS NULL AND grown > 1 AND pg_temp.noise('delinquent ' || id) < 0.06 AND id > 1 AS delinquent,
       CASE WHEN country IN ('DE', 'FR', 'NL', 'ES', 'IE', 'IT', 'AT', 'FI') AND pg_temp.noise('sepa ' || id) < 0.4 THEN 'sepa_debit'
            WHEN grown = 5 AND pg_temp.noise('wire ' || id) < 0.6 THEN 'wire'
            WHEN country IN ('US', 'CA') AND pg_temp.noise('ach ' || id) < 0.18 THEN 'ach'
            ELSE 'card' END::billing.payment_method AS method,
       CASE WHEN id = 1 THEN 6
            ELSE (ARRAY[1, 1, 2, 4, 8])[grown] + floor(pg_temp.noise('users ' || id) * (ARRAY[2, 3, 7, 9, 13])[grown])::int END AS users,
       CASE WHEN id = 1 THEN 14
            ELSE (ARRAY[1, 1, 3, 6, 12])[grown] + floor(pg_temp.noise('monitors ' || id) * (ARRAY[2, 5, 8, 15, 19])[grown])::int END AS monitors,
       least(coalesce(churned_at, timestamptz '2026-10-31 23:59:59+00'), timestamptz '2026-10-31 23:59:59+00') AS ended_at
FROM (
    SELECT id, name, slug, country, created_at, started, home,
           CASE WHEN upgraded_at < least(churned_at, timestamptz '2026-10-15+00') THEN started + 1 ELSE started END AS grown,
           CASE WHEN upgraded_at < least(churned_at, timestamptz '2026-10-15+00') THEN upgraded_at END AS upgraded_at,
           CASE WHEN churned_at < timestamptz '2026-10-25+00' THEN churned_at END AS churned_at
    FROM (
        SELECT s.id, c.name, s.country, s.created_at, s.started,
               replace(lower(c.name), ' ', '-') AS slug,
               CASE WHEN s.country IN ('US', 'CA', 'MX') THEN CASE WHEN pg_temp.noise('coast ' || s.id) < 0.62 THEN 'us-east' ELSE 'us-west' END
                    WHEN s.country = 'BR' THEN 'us-east'
                    WHEN s.country IN ('GB', 'IE', 'FR', 'ES', 'NL') THEN 'eu-west'
                    WHEN s.country IN ('IN', 'SG') THEN 'ap-south'
                    WHEN s.country IN ('JP', 'AU') THEN 'ap-northeast'
                    ELSE 'eu-central' END AS home,
               CASE WHEN s.started < 5 AND (s.id = 1 OR pg_temp.noise('upgrade ' || s.id) < 0.26)
                    THEN greatest(s.created_at + make_interval(days => 45 + floor(pg_temp.noise('upgrade after ' || s.id) * 380)::int,
                                                              secs => floor(pg_temp.noise('upgrade time ' || s.id) * 36000)),
                                  CASE WHEN s.started = 4 THEN timestamptz '2025-06-02+00' + make_interval(secs => floor(pg_temp.noise('upgrade time ' || s.id) * 5000000)) END) END AS upgraded_at,
               CASE WHEN s.id > 1 AND pg_temp.noise('churn ' || s.id) < (ARRAY[0.55, 0.40, 0.25, 0.14, 0.06])[s.started]
                    THEN s.created_at + make_interval(days => 25 + floor(power(pg_temp.noise('churn after ' || s.id), 1.3) * 640)::int,
                                                     secs => floor(pg_temp.noise('churn time ' || s.id) * 80000)) END AS churned_at
        FROM (
            SELECT row_number() OVER (ORDER BY created_at, key) AS id, key, age, created_at,
                   CASE WHEN row_number() OVER (ORDER BY created_at, key) = 1 THEN 'GB' ELSE country END AS country,
                   CASE WHEN row_number() OVER (ORDER BY created_at, key) = 1 THEN 3
                        WHEN plan < 0.30 - 0.10 * age THEN 1
                        WHEN plan < 0.75 - 0.25 * age THEN 2
                        WHEN plan < 0.93 - 0.13 * age THEN 3
                        WHEN plan < 0.99 - 0.04 * age OR created_at < timestamptz '2025-06-02+00' THEN 4
                        ELSE 5 END AS started
            FROM (
                SELECT day || ' ' || k AS key,
                       n / 729.0 AS age,
                       (day + make_interval(secs => 25200 + floor(pg_temp.noise('signup time ' || day || ' ' || k) * 50400))) AT TIME ZONE 'UTC' AS created_at,
                       pg_temp.noise('plan ' || day || ' ' || k) AS plan,
                       pg_temp.pick(ARRAY['US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US', 'US',
                                          'GB', 'GB', 'GB', 'GB', 'GB', 'DE', 'DE', 'DE', 'DE', 'CA', 'CA', 'CA', 'FR', 'FR', 'FR', 'NL', 'NL',
                                          'AU', 'AU', 'IN', 'IN', 'ES', 'BR', 'JP', 'JP', 'SE', 'SG', 'IE', 'PL', 'IT', 'CH', 'DK'],
                                    pg_temp.noise('country ' || day || ' ' || k)) AS country
                FROM signups, generate_series(1, signups.accounts) AS k
            ) AS signed
        ) AS s
        JOIN companies c USING (id)
    ) AS planned
) AS lived;

INSERT INTO app.accounts (id, name, slug, country, billing_email, status_page_host, created_at, churned_at)
OVERRIDING SYSTEM VALUE
SELECT id, name, slug, country,
       pg_temp.pick(ARRAY['billing', 'accounts', 'finance', 'ap', 'ops'], pg_temp.noise('billing email ' || id)) || '@' || slug || '.example.com',
       CASE WHEN grown >= 3 AND pg_temp.noise('status page ' || id) < 0.55 THEN 'status.' || slug || '.example.com' END,
       created_at, churned_at
FROM a ORDER BY id;
SELECT setval(pg_get_serial_sequence('app.accounts', 'id'), (SELECT max(id) FROM app.accounts));

-- People: an account's first is its owner, there from the start; the rest join while it lasts.
CREATE TEMP TABLE u ON COMMIT DROP AS
SELECT row_number() OVER (ORDER BY created_at, account_id, k) AS id,
       row_number() OVER (PARTITION BY account_id ORDER BY k) AS nth,
       count(*) OVER (PARTITION BY account_id) AS total,
       *
FROM (
    SELECT DISTINCT ON (a.id, named.first, named.last)
           a.id AS account_id, k, a.slug, a.ended_at, a.churned_at,
           named.first || ' ' || named.last AS name,
           lower(named.first || '.' || named.last) || '@' || a.slug || '.example.com' AS email,
           CASE WHEN k = 1 THEN a.created_at
                ELSE date_trunc('second', a.created_at + (a.ended_at - a.created_at) * 0.8 * pg_temp.noise('user joined ' || a.id || ' ' || k)) END AS created_at
    FROM a, generate_series(1, a.users) AS k,
         LATERAL (SELECT pg_temp.pick(ARRAY['Ines', 'Dana', 'Marcus', 'Priya', 'Tomas', 'Aiko', 'Lena', 'Omar', 'Sofia', 'Jonas',
                                           'Maya', 'Felix', 'Nadia', 'Ravi', 'Clara', 'Hugo', 'Zoe', 'Mateo', 'Anika', 'Elias',
                                           'Noor', 'Lucas', 'Freya', 'Idris', 'Camille', 'Arjun', 'Greta', 'Samir', 'Elena', 'Tobias',
                                           'Yuki', 'Amara', 'Viktor', 'Leila', 'Diego', 'Hana', 'Oskar', 'Imani', 'Pavel', 'Mira',
                                           'Kofi', 'Astrid', 'Dmitri', 'Laila', 'Rafael', 'Sanna', 'Kenji', 'Bianca', 'Emre', 'Talia',
                                           'Nikolai', 'Chiara', 'Andre', 'Selma', 'Wei', 'Carmen', 'Jasper', 'Ayla', 'Stefan', 'Nia'],
                                     pg_temp.noise('first name ' || a.id || ' ' || k)) AS first,
                         pg_temp.pick(ARRAY['Whitlock', 'Okafor', 'Lindqvist', 'Marchetti', 'Nakamura', 'Castellan', 'Devereux',
                                           'Abernathy', 'Vasquez', 'Petrov', 'Halloran', 'Mbeki', 'Sorensen', 'Kowalczyk', 'Fairbanks',
                                           'Iyer', 'Delacroix', 'Brennan', 'Yamada', 'Oyelaran', 'Hartmann', 'Novak', 'Ferreira',
                                           'Lindholm', 'Castillo', 'Bergstrom', 'Adeyemi', 'Rosenthal', 'Moreau', 'Tanaka', 'Eriksen',
                                           'Varga', 'Haddad', 'Jovanovic', 'Mwangi', 'Cardenas', 'Blackwood', 'Romano', 'Aziz',
                                           'Thackeray', 'Pemberton', 'Navarro', 'Olsen', 'Dubois', 'Kuznetsov', 'Sato', 'Banerjee',
                                           'Achterberg', 'Holloway', 'Underhill', 'Ashworth', 'Quintero', 'Lachance', 'Baptiste',
                                           'Voss', 'Engel', 'Keane', 'Sandoval', 'Osei', 'Winterbourne', 'Rahman', 'Ishikawa',
                                           'Fontaine', 'Drummond', 'Ekstrom', 'Stavros', 'Radcliffe', 'Merriweather', 'Tolliver',
                                           'Vandermeer'],
                                     pg_temp.noise('last name ' || a.id || ' ' || k)) AS last) AS named
    ORDER BY a.id, named.first, named.last, k
) AS people;

INSERT INTO app.users (id, account_id, email, name, role, last_seen_at, created_at)
OVERRIDING SYSTEM VALUE
SELECT id, account_id, email, name,
       CASE WHEN nth = 1 THEN 'owner'
            ELSE pg_temp.pick(ARRAY['admin', 'admin', 'member', 'member', 'member', 'member', 'member', 'viewer', 'viewer', 'billing'],
                              pg_temp.noise('role ' || id)) END::app.user_role,
       CASE WHEN pg_temp.noise('seen ' || id) < 0.93
            THEN greatest(created_at, ended_at - make_interval(secs => floor(power(pg_temp.noise('seen ago ' || id), 3) * 5184000))) END,
       created_at
FROM u ORDER BY id;
SELECT setval(pg_get_serial_sequence('app.users', 'id'), (SELECT max(id) FROM app.users));
CREATE INDEX ON u (account_id);

-- What an account watches, most often its HTTP endpoints, mostly from the region nearest it.
CREATE TEMP TABLE m ON COMMIT DROP AS
SELECT row_number() OVER (ORDER BY created_at, account_id, nth) AS id, *
FROM (
    SELECT a.id AS account_id, a.slug, a.ended_at, a.churned_at, t.nth, t.name, t.kind,
           CASE t.kind WHEN 'http' THEN 'https://' || t.host || '.' || a.slug || '.example.com' || t.path
                       WHEN 'tcp' THEN 'tcp://' || t.host || '.' || a.slug || '.example.com' || t.path
                       WHEN 'ping' THEN 'ping://' || t.host || '.' || a.slug || '.example.com'
                       ELSE 'https://beat.acme.example.com/' || substr(md5('beat ' || a.id || t.name), 1, 12) END AS url,
           CASE WHEN a.id = 1 THEN CASE WHEN t.name IN ('Mobile API', 'Docs') THEN 'us-east' WHEN t.name = 'Load balancer' THEN 'eu-central' ELSE 'eu-west' END
                WHEN pg_temp.noise('region ' || a.id || t.name) < 0.75 THEN a.home
                ELSE pg_temp.pick(ARRAY['us-east', 'us-west', 'eu-west', 'eu-central', 'ap-south', 'ap-northeast'],
                                  pg_temp.noise('other region ' || a.id || t.name)) END AS region,
           CASE t.kind WHEN 'http' THEN (ARRAY[30, 60, 60, 300])[1 + floor(pg_temp.noise('interval ' || a.id || t.name) * 4)::int]
                       WHEN 'tcp' THEN (ARRAY[60, 60, 120])[1 + floor(pg_temp.noise('interval ' || a.id || t.name) * 3)::int]
                       WHEN 'ping' THEN (ARRAY[30, 60])[1 + floor(pg_temp.noise('interval ' || a.id || t.name) * 2)::int]
                       ELSE (ARRAY[900, 3600, 86400, 86400])[1 + floor(pg_temp.noise('interval ' || a.id || t.name) * 4)::int] END AS interval_seconds,
           pg_temp.noise('paused ' || a.id || t.name) < 0.07 AND a.id > 1 AS paused,
           pg_temp.noise('flaky ' || a.id || t.name) < 0.08 OR (a.id = 1 AND t.name = 'Checkout') AS flaky,
           CASE WHEN t.nth = 1 THEN a.created_at + interval '9 minutes'
                ELSE date_trunc('second', a.created_at + (a.ended_at - a.created_at) * 0.7 * power(pg_temp.noise('monitor made ' || a.id || t.name), 2)) END AS created_at
    FROM a,
         LATERAL (SELECT row_number() OVER (ORDER BY CASE WHEN a.id = 1 THEN array_position(ARRAY['API', 'Web app', 'Checkout', 'Marketing site', 'Auth', 'Webhooks', 'Mobile API',
                                                                                                  'Docs', 'Postgres primary', 'Postgres replica', 'Redis', 'Load balancer',
                                                                                                  'Nightly backup', 'Invoice run'], name) END,
                                                     -ln(1 - pg_temp.noise('monitor ' || a.id || name)) / common) AS nth, *
                  FROM (VALUES ('API', 'http', 'api', '/healthz', 12), ('Web app', 'http', 'app', '/', 9),
                               ('Marketing site', 'http', 'www', '/', 5), ('Checkout', 'http', 'checkout', '/health', 4),
                               ('Status page', 'http', 'status', '/', 2), ('Docs', 'http', 'docs', '/', 3),
                               ('Auth', 'http', 'auth', '/.well-known/openid-configuration', 3),
                               ('Admin', 'http', 'admin', '/login', 2), ('GraphQL', 'http', 'api', '/graphql', 2),
                               ('Webhooks', 'http', 'hooks', '/ping', 2), ('CDN', 'http', 'cdn', '/robots.txt', 2),
                               ('Search', 'http', 'search', '/health', 2), ('Billing portal', 'http', 'billing', '/health', 2),
                               ('Mobile API', 'http', 'm', '/v2/health', 2), ('Partner API', 'http', 'partners', '/v1/status', 1),
                               ('Postgres primary', 'tcp', 'db-1', ':5432', 3), ('Postgres replica', 'tcp', 'db-2', ':5432', 1.5),
                               ('Redis', 'tcp', 'cache', ':6379', 2), ('RabbitMQ', 'tcp', 'mq', ':5672', 1),
                               ('SMTP relay', 'tcp', 'smtp', ':587', 1), ('SSH bastion', 'tcp', 'bastion', ':22', 1),
                               ('Kafka broker', 'tcp', 'kafka-1', ':9092', 1), ('Edge router', 'ping', 'edge', '', 1),
                               ('VPN gateway', 'ping', 'vpn', '', 1), ('Office uplink', 'ping', 'office', '', 1),
                               ('Load balancer', 'ping', 'lb', '', 1.5), ('Nightly backup', 'cron', '', '', 3),
                               ('Invoice run', 'cron', '', '', 1), ('Report export', 'cron', '', '', 1),
                               ('Cache warm-up', 'cron', '', '', 1), ('Data sync', 'cron', '', '', 1.5),
                               ('Certificate renewal', 'cron', '', '', 1)) AS templates (name, kind, host, path, common)) AS t
    WHERE t.nth <= a.monitors
) AS made;

INSERT INTO app.monitors (id, account_id, name, url, kind, region, interval_seconds, paused, created_at)
OVERRIDING SYSTEM VALUE
SELECT id, account_id, name, url, kind::app.monitor_kind, region, interval_seconds, paused, created_at
FROM m ORDER BY id;
SELECT setval(pg_get_serial_sequence('app.monitors', 'id'), (SELECT max(id) FROM app.monitors));

-- A region's day, shared by every monitor in it: eu-west is slow and failing from 2026-09-08 to 2026-09-24.
CREATE TEMP TABLE weather ON COMMIT DROP AS
SELECT r.code AS region, d.day,
       (0.94 + 0.12 * pg_temp.noise('latency ' || r.code || d.day))
       * CASE WHEN extract(isodow FROM d.day) >= 6 THEN 0.95 ELSE 1 END
       * CASE WHEN r.code <> 'eu-west' THEN 1
              WHEN d.day BETWEEN date '2026-09-08' AND date '2026-09-10' THEN 1.5
              WHEN d.day BETWEEN date '2026-09-11' AND date '2026-09-20' THEN 2.4 + 0.5 * pg_temp.noise('slow ' || d.day)
              WHEN d.day BETWEEN date '2026-09-21' AND date '2026-09-24' THEN 1.6
              ELSE 1 END AS slow,
       CASE WHEN r.code = 'eu-west' AND d.day BETWEEN date '2026-09-08' AND date '2026-09-24' THEN 9 ELSE 1 END AS failing
FROM app.regions r, days d
WHERE d.day >= date '2026-08-03';

-- OFFSET 0 keeps a row's hash computed once: without it the planner copies the md5 into every use of its parts.
INSERT INTO app.check_rollups (monitor_id, day, region, checks, failures, p50_ms, p95_ms)
SELECT m.id, w.day, m.region, m.checks,
       least(m.checks, CASE WHEN r.burst < 0.004 THEN ceil(m.checks * (0.05 + 0.3 * r.fail))
                            ELSE floor(m.checks * m.failure_rate * w.failing * -ln(1 - r.fail)) END)::int,
       l.p50::int,
       (l.p50 * (2.0 + 1.5 * r.tail) * CASE WHEN w.slow > 1.3 THEN 1.25 ELSE 1 END)::int
FROM (
    SELECT *, (86400 / interval_seconds)::int AS checks,
           CASE WHEN flaky THEN 0.004 + 0.02 * pg_temp.noise('failure rate ' || id)
                ELSE 0.00005 + 0.0011 * power(pg_temp.noise('failure rate ' || id), 2) END AS failure_rate,
           CASE kind WHEN 'http' THEN 1 WHEN 'tcp' THEN 0.12 WHEN 'ping' THEN 0.3 END
           * (ARRAY[95, 110, 120, 105, 180, 150])[array_position(ARRAY['us-east', 'us-west', 'eu-west', 'eu-central', 'ap-south', 'ap-northeast'], region)]
           * (0.6 + 1.2 * pg_temp.noise('latency of ' || id)) AS latency
    FROM m
    WHERE NOT paused
) AS m
JOIN weather w ON w.region = m.region AND w.day >= m.created_at::date AND (m.churned_at IS NULL OR w.day < m.churned_at::date)
CROSS JOIN LATERAL (SELECT md5('rollup ' || m.id || w.day) AS h OFFSET 0) AS hashed
CROSS JOIN LATERAL (SELECT pg_temp.part(h, 1) AS fail, pg_temp.part(h, 2) AS spread, pg_temp.part(h, 3) AS tail, pg_temp.part(h, 4) AS burst OFFSET 0) AS r
CROSS JOIN LATERAL (SELECT m.latency * w.slow * (0.94 + 0.12 * r.spread) AS p50) AS l
ORDER BY m.id, w.day;

-- The keys of the one large table come after its rows: checked a row at a time, they cost the load seconds.
ALTER TABLE app.check_rollups
    ADD PRIMARY KEY (monitor_id, day),
    ADD FOREIGN KEY (monitor_id) REFERENCES app.monitors (id) ON DELETE CASCADE,
    ADD CONSTRAINT check_rollups_failures_within_checks CHECK (failures BETWEEN 0 AND checks);

-- Incidents: a monitor's own over its life, a DNS provider's outage on 2025-06-17, eu-west's bad weeks, and the few
-- still open as the data ends, three of them Hartwell Freight's.
CREATE TEMP TABLE i ON COMMIT DROP AS
SELECT row_number() OVER (ORDER BY started_at, monitor_id, key) AS id, *
FROM (
    SELECT m.id AS monitor_id, m.account_id, 'own ' || k AS key, NULL AS cause,
           date_trunc('second', m.created_at + (m.ended_at - m.created_at) * pg_temp.noise('incident at ' || m.id || ' ' || k)) AS started_at,
           pg_temp.noise('incident severity ' || m.id || ' ' || k) AS severity,
           m.kind, m.region, m.ended_at
    FROM m,
         LATERAL (SELECT CASE WHEN m.flaky THEN 7 ELSE 0.8 END
                         * extract(epoch FROM m.ended_at - m.created_at) / 31557600
                         * (0.4 + 1.2 * pg_temp.noise('incidents ' || m.id)) AS expected) AS e,
         LATERAL generate_series(1, floor(e.expected)::int + (pg_temp.noise('incident part ' || m.id) < e.expected - floor(e.expected))::int) AS k
    WHERE NOT m.paused
    UNION ALL
    SELECT m.id, m.account_id, 'dns', 'DNS provider outage',
           timestamptz '2025-06-17 13:42:00+00' + make_interval(secs => floor(pg_temp.noise('dns at ' || m.id) * 1500)),
           0.55 + 0.45 * pg_temp.noise('dns severity ' || m.id), m.kind, m.region, m.ended_at
    FROM m
    WHERE m.kind = 'http' AND NOT m.paused AND m.created_at < timestamptz '2025-06-17+00' AND m.ended_at > timestamptz '2025-06-18+00'
      AND pg_temp.noise('dns ' || m.id) < 0.22
    UNION ALL
    SELECT m.id, m.account_id, 'weather ' || k, 'Packet loss in eu-west',
           timestamptz '2026-09-08 06:00:00+00' + make_interval(secs => floor(pg_temp.noise('weather at ' || m.id || ' ' || k) * 1400000)),
           0.35 + 0.65 * pg_temp.noise('weather severity ' || m.id || ' ' || k), m.kind, m.region, m.ended_at
    FROM m, generate_series(1, 2) AS k
    WHERE m.region = 'eu-west' AND NOT m.paused AND m.kind <> 'cron' AND m.created_at < timestamptz '2026-09-08+00' AND m.ended_at > timestamptz '2026-09-25+00'
      AND pg_temp.noise('weather ' || m.id || ' ' || k) < 0.3
    UNION ALL
    SELECT m.id, m.account_id, 'open', open.cause, open.started_at, open.severity, m.kind, m.region, m.ended_at
    FROM m
    JOIN (VALUES ('Checkout', 'HTTP 502 from upstream', timestamptz '2026-10-31 21:14:09+00', 0.95),
                 ('Postgres replica', 'Replication lag above threshold', timestamptz '2026-10-31 19:52:40+00', 0.8),
                 ('Nightly backup', 'Scheduled run missed', timestamptz '2026-10-31 03:30:00+00', 0.3)) AS open (name, cause, started_at, severity)
        ON open.name = m.name
    WHERE m.account_id = 1
) AS found;

INSERT INTO app.incidents (id, monitor_id, severity, cause, started_at, resolved_at)
OVERRIDING SYSTEM VALUE
SELECT i.id, i.monitor_id, s.severity,
       coalesce(i.cause, CASE i.kind
           WHEN 'cron' THEN pg_temp.pick(ARRAY['Scheduled run missed', 'Scheduled run missed', 'Job exited with status 1', 'Job ran past its deadline'], c.pick)
           WHEN 'ping' THEN pg_temp.pick(ARRAY['Packet loss above threshold', 'Host unreachable', 'Latency above threshold'], c.pick)
           WHEN 'tcp' THEN pg_temp.pick(ARRAY['Connection refused', 'Connection timed out', 'Connection timed out', 'TLS handshake failed', 'Replication lag above threshold'], c.pick)
           ELSE pg_temp.pick(ARRAY['HTTP 502 from upstream', 'HTTP 503 service unavailable', 'HTTP 500 internal server error', 'Connection timed out',
                                   'Connection timed out', 'TLS certificate expired', 'DNS resolution failed', 'Response time above threshold',
                                   'Response time above threshold', 'Keyword missing from response', 'HTTP 429 rate limited'], c.pick) END),
       i.started_at,
       CASE WHEN i.key = 'open' OR (i.started_at > timestamptz '2026-10-30 12:00+00' AND pg_temp.noise('still open ' || i.id) < 0.45) THEN NULL
            ELSE i.started_at + make_interval(secs => CASE s.severity WHEN 'minor' THEN 90 + floor(power(c.took, 2) * 1500)
                                                                      WHEN 'major' THEN 600 + floor(power(c.took, 2) * 7200)
                                                                      ELSE 1500 + floor(power(c.took, 2) * 21600) END) END
FROM i,
     LATERAL (SELECT CASE WHEN i.severity < 0.62 THEN 'minor' WHEN i.severity < 0.9 THEN 'major' ELSE 'critical' END::app.severity AS severity) AS s,
     LATERAL (SELECT pg_temp.noise('cause ' || i.id) AS pick, pg_temp.noise('took ' || i.id) AS took) AS c
ORDER BY i.id;
SELECT setval(pg_get_serial_sequence('app.incidents', 'id'), (SELECT max(id) FROM app.incidents));

-- An incident pages by its severity, and someone of the account acknowledges the first alert most of the time.
INSERT INTO app.alerts (incident_id, channel, sent_at, acknowledged_at, acknowledged_by)
SELECT n.id, c.channel::app.alert_channel, s.sent_at,
       CASE WHEN step = 1 AND who.id IS NOT NULL THEN s.sent_at + make_interval(secs => 20 + floor(power(pg_temp.noise('acknowledged after ' || n.id), 2) * 2400)) END,
       CASE WHEN step = 1 THEN who.id END
FROM app.incidents n
JOIN i USING (id)
CROSS JOIN LATERAL generate_series(1, CASE n.severity WHEN 'minor' THEN 1 WHEN 'major' THEN 2 ELSE 3 END) AS step
CROSS JOIN LATERAL (SELECT CASE n.severity
                               WHEN 'critical' THEN (ARRAY['pagerduty', 'sms', 'slack'])[step]
                               WHEN 'major' THEN (ARRAY['slack', 'email'])[step]
                               ELSE pg_temp.pick(ARRAY['email', 'email', 'email', 'slack', 'slack', 'webhook'], pg_temp.noise('channel ' || n.id)) END AS channel) AS c
CROSS JOIN LATERAL (SELECT n.started_at + make_interval(secs => 15 + 25 * step + floor(pg_temp.noise('sent ' || n.id || ' ' || step) * 40)) AS sent_at) AS s
LEFT JOIN u who ON who.account_id = i.account_id
               AND who.nth = 1 + floor(pg_temp.noise('acknowledged by ' || n.id) * who.total)::int
               AND who.created_at < n.started_at
               AND n.resolved_at IS NOT NULL
               AND pg_temp.noise('acknowledged ' || n.id) < CASE n.severity WHEN 'minor' THEN 0.6 ELSE 0.92 END
ORDER BY s.sent_at, n.id, step;

INSERT INTO app.api_keys (account_id, name, prefix, scopes, created_by, created_at, last_used_at, revoked_at)
SELECT a.id, t.name, 'ak_live_' || substr(md5('key ' || a.id || t.name), 1, 8), t.scopes, who.id, made.created_at,
       CASE WHEN pg_temp.noise('key used ' || a.id || t.name) < 0.88
            THEN date_trunc('second', made.created_at + (coalesce(gone.revoked_at, a.ended_at) - made.created_at) * (1 - power(pg_temp.noise('key last used ' || a.id || t.name), 4))) END,
       gone.revoked_at
FROM a
CROSS JOIN LATERAL (SELECT row_number() OVER (ORDER BY pg_temp.noise('key order ' || a.id || name)) AS nth, *
                    FROM (VALUES ('Terraform', ARRAY['monitors:read', 'monitors:write']),
                                 ('CI deploy hook', ARRAY['monitors:write', 'maintenance:write']),
                                 ('Grafana datasource', ARRAY['monitors:read', 'checks:read']),
                                 ('Status page', ARRAY['incidents:read', 'status:write']),
                                 ('Internal dashboard', ARRAY['monitors:read', 'incidents:read', 'checks:read']),
                                 ('PagerDuty sync', ARRAY['incidents:read', 'incidents:write', 'alerts:write']),
                                 ('Read-only reporting', ARRAY['checks:read']),
                                 ('Backstage plugin', ARRAY['monitors:read', 'incidents:read']),
                                 ('Mobile app', ARRAY['monitors:read', 'incidents:read', 'alerts:write']),
                                 ('Data warehouse export', ARRAY['checks:read', 'incidents:read', 'billing:read'])) AS names (name, scopes)) AS t
CROSS JOIN LATERAL (SELECT date_trunc('second', a.created_at + (a.ended_at - a.created_at) * 0.9 * pg_temp.noise('key made ' || a.id || t.name)) AS created_at) AS made
CROSS JOIN LATERAL (SELECT CASE WHEN pg_temp.noise('key revoked ' || a.id || t.name) < 0.12
                                THEN date_trunc('second', made.created_at + (a.ended_at - made.created_at) * pg_temp.noise('key revoked at ' || a.id || t.name)) END AS revoked_at) AS gone
LEFT JOIN LATERAL (SELECT id FROM u WHERE u.account_id = a.id AND u.created_at <= made.created_at ORDER BY pg_temp.noise('key by ' || u.id || t.name) LIMIT 1) AS who ON true
WHERE t.nth <= (ARRAY[0, 1, 2, 3, 5])[a.grown] + floor(pg_temp.noise('keys ' || a.id) * 2)::int
ORDER BY made.created_at, a.id;

-- Product analytics, each event's details as JSON in the shape its name gives it.
INSERT INTO app.events (account_id, user_id, name, properties, occurred_at)
SELECT a.id, who.id, e.name,
       CASE e.name
           WHEN 'user.signed_in' THEN jsonb_build_object(
               'method', pg_temp.pick(ARRAY['password', 'password', 'sso', 'sso', 'magic_link', 'passkey'], x.one),
               'ip', '203.0.113.' || 1 + floor(x.two * 254)::int,
               'device', pg_temp.pick(ARRAY['{"browser": "Chrome 141", "os": "macOS"}', '{"browser": "Chrome 141", "os": "Windows"}',
                                            '{"browser": "Chrome 141", "os": "Linux"}', '{"browser": "Firefox 144", "os": "Linux"}',
                                            '{"browser": "Firefox 144", "os": "Windows"}', '{"browser": "Safari 19", "os": "macOS"}',
                                            '{"browser": "Safari 19", "os": "iOS"}', '{"browser": "Edge 141", "os": "Windows"}',
                                            '{"browser": "Chrome 141", "os": "Android"}'], x.three)::jsonb)
           WHEN 'monitor.created' THEN jsonb_build_object(
               'monitor', jsonb_build_object('name', pg_temp.pick(ARRAY['API', 'Web app', 'Checkout', 'Docs', 'Auth', 'Postgres primary', 'Nightly backup'], x.one),
                                             'kind', pg_temp.pick(ARRAY['http', 'http', 'http', 'tcp', 'ping', 'cron'], x.two),
                                             'region', pg_temp.pick(ARRAY['us-east', 'us-west', 'eu-west', 'eu-central', 'ap-south', 'ap-northeast'], x.three)),
               'interval_seconds', (ARRAY[30, 60, 300])[1 + floor(x.four * 3)::int],
               'source', pg_temp.pick(ARRAY['dashboard', 'dashboard', 'api', 'terraform'], x.five))
           WHEN 'monitor.paused' THEN jsonb_build_object(
               'monitor_id', 1 + floor(x.one * 9000)::int,
               'reason', pg_temp.pick(ARRAY['maintenance window', 'deploy in progress', 'migrating hosts', 'noisy alert'], x.two),
               'resume_at', to_char(x.at + interval '2 hours', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'))
           WHEN 'alert.acknowledged' THEN jsonb_build_object(
               'incident_id', 1 + floor(x.one * 8000)::int,
               'channel', pg_temp.pick(ARRAY['slack', 'pagerduty', 'email', 'sms'], x.two),
               'seconds_to_acknowledge', 12 + floor(power(x.three, 2) * 1800)::int)
           WHEN 'api_key.created' THEN jsonb_build_object(
               'name', pg_temp.pick(ARRAY['Terraform', 'CI deploy hook', 'Grafana datasource', 'Internal dashboard'], x.one),
               'scopes', (ARRAY['["monitors:read"]', '["monitors:read", "monitors:write"]', '["checks:read", "incidents:read"]'])[1 + floor(x.two * 3)::int]::jsonb)
           WHEN 'plan.changed' THEN jsonb_build_object(
               'from', (ARRAY['free', 'starter', 'team', 'business'])[1 + floor(x.one * 4)::int],
               'to', (ARRAY['starter', 'team', 'business', 'enterprise'])[1 + floor(x.one * 4)::int],
               'seats', 2 + floor(x.two * 40)::int,
               'proration_cents', floor(x.three * 20000)::int)
           WHEN 'status_page.published' THEN jsonb_build_object(
               'host', 'status.' || a.slug || '.example.com',
               'components', jsonb_build_array('API', 'Web app', pg_temp.pick(ARRAY['Checkout', 'Docs', 'Webhooks', 'Auth'], x.one)),
               'theme', jsonb_build_object('mode', pg_temp.pick(ARRAY['light', 'dark', 'auto'], x.two), 'accent', '#' || substr(md5('accent ' || a.id), 1, 6)))
           WHEN 'user.invited' THEN jsonb_build_object(
               'email', lower(pg_temp.pick(ARRAY['Ines', 'Dana', 'Marcus', 'Priya', 'Lena', 'Omar', 'Sofia', 'Jonas'], x.one)) || '@' || a.slug || '.example.com',
               'role', pg_temp.pick(ARRAY['admin', 'member', 'member', 'viewer'], x.two))
           WHEN 'integration.connected' THEN jsonb_build_object(
               'provider', pg_temp.pick(ARRAY['slack', 'pagerduty', 'opsgenie', 'teams', 'webhook'], x.one),
               'channel', pg_temp.pick(ARRAY['#ops-alerts', '#incidents', '#on-call', '#platform'], x.two))
           ELSE jsonb_build_object(
               'format', pg_temp.pick(ARRAY['csv', 'csv', 'pdf', 'json'], x.one),
               'range', jsonb_build_object('from', to_char(x.at - interval '30 days', 'YYYY-MM-DD'), 'to', to_char(x.at, 'YYYY-MM-DD')),
               'rows', 40 + floor(x.two * 5000)::int)
       END,
       x.at
FROM a
CROSS JOIN LATERAL generate_series(1, greatest(2, floor((2 + 9 * a.grown) * (0.5 + pg_temp.noise('events ' || a.id))
                                                        * extract(epoch FROM a.ended_at - a.created_at) / 31557600)::int)) AS seq
CROSS JOIN LATERAL (SELECT md5('event ' || a.id || ' ' || seq) AS h) AS hashed
CROSS JOIN LATERAL (SELECT pg_temp.part(h, 1) AS one, pg_temp.part(h, 2) AS two, pg_temp.part(h, 3) AS three,
                           pg_temp.part(h, 4) AS four, pg_temp.part(h, 5) AS five,
                           date_trunc('second', a.created_at + (a.ended_at - a.created_at) * pg_temp.noise('event at ' || a.id || ' ' || seq)) AS at) AS x
CROSS JOIN LATERAL (SELECT pg_temp.pick(ARRAY['user.signed_in', 'user.signed_in', 'user.signed_in', 'user.signed_in', 'user.signed_in',
                                             'monitor.created', 'monitor.created', 'monitor.paused', 'alert.acknowledged', 'alert.acknowledged',
                                             'api_key.created', 'plan.changed', 'status_page.published', 'user.invited', 'user.invited',
                                             'integration.connected', 'report.exported', 'report.exported'],
                                       pg_temp.noise('event name ' || a.id || ' ' || seq)) AS name) AS e
LEFT JOIN LATERAL (SELECT id FROM u
                   WHERE u.account_id = a.id AND u.created_at <= x.at AND pg_temp.noise('event by ' || a.id || ' ' || seq) < 0.93
                   ORDER BY md5(u.id || ' ' || seq) LIMIT 1) AS who ON true
ORDER BY x.at, a.id, seq;

-- A subscription for the plan an account started on, and a second when it moved up.
CREATE TEMP TABLE s ON COMMIT DROP AS
SELECT row_number() OVER (ORDER BY started_at, account_id) AS id, *
FROM (
    SELECT a.id AS account_id, a.started AS plan_id, a.created_at AS started_at, coalesce(a.upgraded_at, a.churned_at) AS canceled_at,
           a.upgraded_at IS NULL AS latest, a.delinquent, a.method,
           CASE WHEN a.upgraded_at IS NULL THEN a.users ELSE greatest(1, a.users * 6 / 10) END AS people
    FROM a
    UNION ALL
    SELECT a.id, a.grown, a.upgraded_at, a.churned_at, true, a.delinquent, a.method, a.users
    FROM a WHERE a.upgraded_at IS NOT NULL
) AS subscribed;

INSERT INTO billing.subscriptions (id, account_id, plan_id, status, seats, mrr_cents, started_at, canceled_at)
OVERRIDING SYSTEM VALUE
SELECT s.id, s.account_id, s.plan_id,
       CASE WHEN s.canceled_at IS NOT NULL THEN 'canceled'
            WHEN s.delinquent THEN 'past_due'
            WHEN s.plan_id > 1 AND s.started_at > timestamptz '2026-10-17+00' THEN 'trialing'
            ELSE 'active' END::billing.subscription_status,
       n.seats,
       CASE WHEN p.price_cents = 0 THEN 0
            ELSE p.price_cents / CASE p."interval" WHEN 'year' THEN 12 ELSE 1 END + greatest(0, n.seats - p.seats_included) * p.extra_seat_cents END,
       s.started_at, s.canceled_at
FROM s
JOIN billing.plans p ON p.id = s.plan_id
CROSS JOIN LATERAL (SELECT CASE s.plan_id WHEN 1 THEN 1
                                          WHEN 2 THEN least(3, s.people)
                                          WHEN 3 THEN s.people + floor(pg_temp.noise('seats ' || s.id) * 5)::int
                                          WHEN 4 THEN s.people + 6 + floor(pg_temp.noise('seats ' || s.id) * 26)::int
                                          ELSE s.people + 25 + floor(pg_temp.noise('seats ' || s.id) * 70)::int END AS seats) AS n
ORDER BY s.id;
SELECT setval(pg_get_serial_sequence('billing.subscriptions', 'id'), (SELECT max(id) FROM billing.subscriptions));

-- A paid subscription bills each period it lasts. Nearly all are paid; an account whose payments are failing owes
-- its latest, one that left often owes its last, and October's newest are still open.
CREATE TEMP TABLE v ON COMMIT DROP AS
SELECT row_number() OVER (ORDER BY issued_at, subscription_id) AS id, *,
       count(*) OVER (PARTITION BY subscription_id) - row_number() OVER (PARTITION BY subscription_id ORDER BY issued_at) AS later
FROM (
    SELECT s.id AS subscription_id, s.account_id, s.method, s.delinquent, s.latest, s.canceled_at, p."interval",
           b.mrr_cents * CASE p."interval" WHEN 'year' THEN 12 ELSE 1 END AS amount_cents,
           s.started_at + CASE p."interval" WHEN 'year' THEN make_interval(years => k) ELSE make_interval(months => k) END AS issued_at
    FROM s
    JOIN billing.subscriptions b USING (id)
    JOIN billing.plans p ON p.id = s.plan_id
    CROSS JOIN generate_series(0, 24) AS k
    WHERE b.mrr_cents > 0
) AS billed
WHERE issued_at < least(coalesce(canceled_at, 'infinity'), timestamptz '2026-11-01+00');

INSERT INTO billing.invoices (id, account_id, subscription_id, amount_cents, status, issued_at, due_at, paid_at)
OVERRIDING SYSTEM VALUE
SELECT v.id, v.account_id, v.subscription_id, v.amount_cents, t.status, v.issued_at,
       v.issued_at + CASE v."interval" WHEN 'year' THEN interval '30 days' ELSE interval '14 days' END,
       CASE WHEN t.status = 'paid' THEN d.paid_at END
FROM v,
     LATERAL (SELECT pg_temp.noise('invoice ' || v.id) AS fate,
                     v.issued_at + make_interval(secs => CASE v.method WHEN 'card' THEN 40 + floor(pg_temp.noise('paid after ' || v.id) * 7200)
                                                                      WHEN 'wire' THEN 259200 + floor(pg_temp.noise('paid after ' || v.id) * 1900800)
                                                                      ELSE 172800 + floor(pg_temp.noise('paid after ' || v.id) * 345600) END) AS paid_at) AS d,
     LATERAL (SELECT CASE WHEN v.issued_at > timestamptz '2026-10-31+00' THEN 'draft'
                          WHEN v.delinquent AND v.latest AND v.later < 1 + floor(d.fate * 3)::int
                              THEN CASE WHEN v.issued_at < timestamptz '2026-10-17+00' THEN 'overdue' ELSE 'open' END
                          WHEN v.later = 0 AND v.latest AND v.canceled_at IS NOT NULL AND d.fate < 0.3 THEN 'overdue'
                          WHEN v.later = 0 AND v.latest AND v.canceled_at IS NOT NULL AND d.fate < 0.4 THEN 'void'
                          WHEN d.fate < 0.004 THEN 'void'
                          WHEN d.paid_at > timestamptz '2026-10-31 23:59:59+00' THEN 'open'
                          ELSE 'paid' END::billing.invoice_status AS status) AS t
ORDER BY v.id;
SELECT setval(pg_get_serial_sequence('billing.invoices', 'id'), (SELECT max(id) FROM billing.invoices));

INSERT INTO billing.payments (invoice_id, method, amount_cents, status, failure_reason, processed_at)
SELECT n.id, v.method, n.amount_cents, t.status::billing.payment_status, t.failure_reason, t.processed_at
FROM billing.invoices n
JOIN v USING (id)
CROSS JOIN LATERAL (
    SELECT CASE WHEN pg_temp.noise('refunded ' || n.id) < 0.004 THEN 'refunded' ELSE 'succeeded' END AS status, NULL AS failure_reason, n.paid_at AS processed_at
    WHERE n.status = 'paid'
    UNION ALL
    SELECT 'failed', pg_temp.pick(CASE v.method WHEN 'card' THEN ARRAY['card_declined', 'card_declined', 'insufficient_funds', 'expired_card']
                                                ELSE ARRAY['insufficient_funds', 'account_closed', 'mandate_revoked'] END,
                                  pg_temp.noise('failure ' || n.id || ' ' || k)),
           n.issued_at + make_interval(days => 3 * (k - 1), secs => 40 + floor(pg_temp.noise('failed at ' || n.id || ' ' || k) * 3000))
    FROM generate_series(1, CASE WHEN n.status = 'overdue' THEN 3
                                 WHEN n.status = 'paid' AND v.method = 'card' AND pg_temp.noise('retried ' || n.id) < 0.06 THEN 1
                                 ELSE 0 END) AS k
    WHERE n.status = 'overdue' OR n.paid_at > n.issued_at + make_interval(days => 3 * (k - 1), secs => 3100)
) AS t
ORDER BY t.processed_at, n.id;

CREATE INDEX users_account_idx ON app.users (account_id);
CREATE INDEX monitors_account_idx ON app.monitors (account_id);
CREATE INDEX monitors_region_idx ON app.monitors (region) WHERE NOT paused;
CREATE INDEX check_rollups_day_idx ON app.check_rollups (day, region);
CREATE INDEX incidents_monitor_idx ON app.incidents (monitor_id, started_at DESC);
CREATE INDEX incidents_open_idx ON app.incidents (started_at) WHERE resolved_at IS NULL;
CREATE INDEX alerts_incident_idx ON app.alerts (incident_id);
CREATE INDEX alerts_acknowledged_by_idx ON app.alerts (acknowledged_by);
CREATE INDEX api_keys_account_idx ON app.api_keys (account_id);
CREATE INDEX api_keys_created_by_idx ON app.api_keys (created_by);
CREATE INDEX events_account_idx ON app.events (account_id, occurred_at DESC);
CREATE INDEX events_user_idx ON app.events (user_id);
CREATE INDEX events_name_idx ON app.events (name, occurred_at DESC);
CREATE INDEX events_properties_idx ON app.events USING gin (properties jsonb_path_ops);
CREATE INDEX subscriptions_plan_idx ON billing.subscriptions (plan_id);
CREATE UNIQUE INDEX subscriptions_live_idx ON billing.subscriptions (account_id) WHERE canceled_at IS NULL;
CREATE INDEX subscriptions_account_idx ON billing.subscriptions (account_id, started_at);
CREATE INDEX invoices_account_idx ON billing.invoices (account_id, issued_at DESC);
CREATE INDEX invoices_subscription_idx ON billing.invoices (subscription_id);
CREATE INDEX invoices_unpaid_idx ON billing.invoices (due_at) WHERE status IN ('open', 'overdue');
CREATE INDEX payments_invoice_idx ON billing.payments (invoice_id);

CREATE FUNCTION app.uptime(checks bigint, failures bigint) RETURNS numeric LANGUAGE sql IMMUTABLE AS $$
    SELECT round(100 * (1 - failures::numeric / nullif(checks, 0)), 3)
$$;
COMMENT ON FUNCTION app.uptime(bigint, bigint) IS 'The percentage of checks that passed.';

CREATE FUNCTION app.monitor_uptime(monitor bigint, days integer DEFAULT 30) RETURNS numeric LANGUAGE sql STABLE AS $$
    SELECT app.uptime(sum(checks), sum(failures))
    FROM app.check_rollups
    WHERE monitor_id = monitor AND day > (SELECT max(day) FROM app.check_rollups) - days
$$;
COMMENT ON FUNCTION app.monitor_uptime(bigint, integer) IS 'A monitor''s uptime over its latest days of checks.';

CREATE VIEW app.open_incidents AS
SELECT i.id, a.name AS account, m.name AS monitor, m.region, i.severity, i.cause, i.started_at
FROM app.incidents i
JOIN app.monitors m ON m.id = i.monitor_id
JOIN app.accounts a ON a.id = m.account_id
WHERE i.resolved_at IS NULL;
COMMENT ON VIEW app.open_incidents IS 'Every incident not yet resolved, with whose it is.';

CREATE VIEW billing.account_plans AS
SELECT a.id AS account_id, a.name AS account, p.name AS plan, s.status, s.seats, s.mrr_cents, s.started_at
FROM billing.subscriptions s
JOIN app.accounts a ON a.id = s.account_id
JOIN billing.plans p ON p.id = s.plan_id
WHERE s.canceled_at IS NULL;
COMMENT ON VIEW billing.account_plans IS 'The plan each current customer is on.';

CREATE MATERIALIZED VIEW app.region_daily AS
SELECT day, region, count(*) AS monitors, sum(checks) AS checks, sum(failures) AS failures,
       app.uptime(sum(checks), sum(failures)) AS uptime_pct,
       round(avg(p50_ms))::integer AS p50_ms,
       round(avg(p95_ms))::integer AS p95_ms
FROM app.check_rollups
GROUP BY day, region;
CREATE UNIQUE INDEX region_daily_idx ON app.region_daily (day, region);
COMMENT ON MATERIALIZED VIEW app.region_daily IS 'Each region''s checks, uptime, and latency by day; refreshed nightly.';

CREATE MATERIALIZED VIEW billing.mrr_monthly AS
SELECT months.month::date AS month, p.name AS plan, count(*) AS subscriptions, sum(s.mrr_cents) / 100 AS mrr
FROM generate_series((SELECT date_trunc('month', min(started_at)) FROM billing.subscriptions),
                     (SELECT date_trunc('month', max(started_at)) FROM billing.subscriptions),
                     interval '1 month') AS months (month)
JOIN billing.subscriptions s ON s.started_at < months.month + interval '1 month'
                            AND (s.canceled_at IS NULL OR s.canceled_at >= months.month + interval '1 month')
JOIN billing.plans p ON p.id = s.plan_id
WHERE s.mrr_cents > 0
GROUP BY months.month, p.id;
CREATE UNIQUE INDEX mrr_monthly_idx ON billing.mrr_monthly (month, plan);
COMMENT ON MATERIALIZED VIEW billing.mrr_monthly IS 'Monthly recurring revenue at each month''s end, by plan.';

ANALYZE;

COMMIT;
