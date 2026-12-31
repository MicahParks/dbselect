--
-- PostgreSQL database dump
--

\restrict FeL9dcyMdW1xcovnIsV6ttgZf31HLFPRfaWJmlLyNcY4fZcOQIa1rkHdaIb8ekM

-- Dumped from database version 19.0 (Debian 19.0-2.pgdg13+1)
-- Dumped by pg_dump version 19.0 (Debian 19.0-2.pgdg13+1)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: first; Type: TABLE; Schema: public; Owner: dbselect
--

CREATE TABLE public.first (
    id integer NOT NULL,
    note text
);


ALTER TABLE public.first OWNER TO dbselect;

--
-- Name: middle; Type: TABLE; Schema: public; Owner: dbselect
--

CREATE TABLE public.middle (
    id integer NOT NULL,
    note text,
    amount numeric(10,2)
);


ALTER TABLE public.middle OWNER TO dbselect;

--
-- Name: the_last; Type: TABLE; Schema: public; Owner: dbselect
--

CREATE TABLE public.the_last (
    id integer NOT NULL,
    note text
);


ALTER TABLE public.the_last OWNER TO dbselect;

--
-- Data for Name: first; Type: TABLE DATA; Schema: public; Owner: dbselect
--

INSERT INTO public.first VALUES (1, 'a');
INSERT INTO public.first VALUES (2, NULL);
INSERT INTO public.first VALUES (3, 'c');


--
-- Data for Name: middle; Type: TABLE DATA; Schema: public; Owner: dbselect
--

INSERT INTO public.middle VALUES (1, 'tab	and \ slash', 1.50);
INSERT INTO public.middle VALUES (2, 'it''s; ),(', NULL);
INSERT INTO public.middle VALUES (3, '', 3.10);
INSERT INTO public.middle VALUES (4, 'note 4', 0.40);
INSERT INTO public.middle VALUES (5, 'note 5', 0.50);
INSERT INTO public.middle VALUES (6, 'note 6', 0.60);
INSERT INTO public.middle VALUES (7, 'note 7', 0.70);
INSERT INTO public.middle VALUES (8, 'note 8', 0.80);
INSERT INTO public.middle VALUES (9, 'note 9', 0.90);
INSERT INTO public.middle VALUES (10, 'note 10', 1.00);
INSERT INTO public.middle VALUES (11, 'note 11', 1.10);
INSERT INTO public.middle VALUES (12, 'note 12', 1.20);
INSERT INTO public.middle VALUES (13, 'note 13', 1.30);
INSERT INTO public.middle VALUES (14, 'note 14', 1.40);
INSERT INTO public.middle VALUES (15, 'note 15', 1.50);
INSERT INTO public.middle VALUES (16, 'note 16', 1.60);
INSERT INTO public.middle VALUES (17, 'note 17', 1.70);
INSERT INTO public.middle VALUES (18, 'note 18', 1.80);
INSERT INTO public.middle VALUES (19, 'note 19', 1.90);
INSERT INTO public.middle VALUES (20, 'note 20', 2.00);
INSERT INTO public.middle VALUES (21, 'note 21', 2.10);
INSERT INTO public.middle VALUES (22, 'note 22', 2.20);
INSERT INTO public.middle VALUES (23, 'note 23', 2.30);
INSERT INTO public.middle VALUES (24, 'note 24', 2.40);
INSERT INTO public.middle VALUES (25, 'note 25', 2.50);
INSERT INTO public.middle VALUES (26, 'note 26', 2.60);
INSERT INTO public.middle VALUES (27, 'note 27', 2.70);
INSERT INTO public.middle VALUES (28, 'note 28', 2.80);
INSERT INTO public.middle VALUES (29, 'note 29', 2.90);
INSERT INTO public.middle VALUES (30, 'note 30', 3.00);
INSERT INTO public.middle VALUES (31, 'note 31', 3.10);
INSERT INTO public.middle VALUES (32, 'note 32', 3.20);
INSERT INTO public.middle VALUES (33, 'note 33', 3.30);
INSERT INTO public.middle VALUES (34, 'note 34', 3.40);
INSERT INTO public.middle VALUES (35, 'note 35', 3.50);
INSERT INTO public.middle VALUES (36, 'note 36', 3.60);
INSERT INTO public.middle VALUES (37, 'note 37', 3.70);
INSERT INTO public.middle VALUES (38, 'note 38', 3.80);
INSERT INTO public.middle VALUES (39, 'note 39', 3.90);
INSERT INTO public.middle VALUES (40, 'note 40', 4.00);
INSERT INTO public.middle VALUES (41, 'note 41', 4.10);
INSERT INTO public.middle VALUES (42, 'note 42', 4.20);
INSERT INTO public.middle VALUES (43, 'note 43', 4.30);
INSERT INTO public.middle VALUES (44, 'note 44', 4.40);
INSERT INTO public.middle VALUES (45, 'note 45', 4.50);
INSERT INTO public.middle VALUES (46, 'note 46', 4.60);
INSERT INTO public.middle VALUES (47, 'note 47', 4.70);
INSERT INTO public.middle VALUES (48, 'note 48', 4.80);
INSERT INTO public.middle VALUES (49, 'note 49', 4.90);
INSERT INTO public.middle VALUES (50, 'note 50', 5.00);
INSERT INTO public.middle VALUES (51, 'note 51', 5.10);
INSERT INTO public.middle VALUES (52, 'note 52', 5.20);
INSERT INTO public.middle VALUES (53, 'note 53', 5.30);
INSERT INTO public.middle VALUES (54, 'note 54', 5.40);
INSERT INTO public.middle VALUES (55, 'note 55', 5.50);
INSERT INTO public.middle VALUES (56, 'note 56', 5.60);
INSERT INTO public.middle VALUES (57, 'note 57', 5.70);
INSERT INTO public.middle VALUES (58, 'note 58', 5.80);
INSERT INTO public.middle VALUES (59, 'note 59', 5.90);
INSERT INTO public.middle VALUES (60, 'note 60', 6.00);


--
-- Data for Name: the_last; Type: TABLE DATA; Schema: public; Owner: dbselect
--

INSERT INTO public.the_last VALUES (1, 'x');
INSERT INTO public.the_last VALUES (2, 'y');


--
-- Name: first first_pkey; Type: CONSTRAINT; Schema: public; Owner: dbselect
--

ALTER TABLE ONLY public.first
    ADD CONSTRAINT first_pkey PRIMARY KEY (id);


--
-- Name: middle middle_pkey; Type: CONSTRAINT; Schema: public; Owner: dbselect
--

ALTER TABLE ONLY public.middle
    ADD CONSTRAINT middle_pkey PRIMARY KEY (id);


--
-- Name: the_last the_last_pkey; Type: CONSTRAINT; Schema: public; Owner: dbselect
--

ALTER TABLE ONLY public.the_last
    ADD CONSTRAINT the_last_pkey PRIMARY KEY (id);


--
-- PostgreSQL database dump complete
--

\unrestrict FeL9dcyMdW1xcovnIsV6ttgZf31HLFPRfaWJmlLyNcY4fZcOQIa1rkHdaIb8ekM

