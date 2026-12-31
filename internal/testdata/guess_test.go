package testdata

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// known are the columns of three well-known schemas, each with its type, what it references after a >, and after a
// colon the generators a person picked for it by hand.
var known = map[string]string{
	"Sakila": `
actor
 actor_id INTEGER PK: sequence
 first_name VARCHAR(45): first_name
 last_name VARCHAR(45): last_name
 last_update DATETIME: moment
country
 country_id INTEGER PK: sequence
 country VARCHAR(50): country
 last_update DATETIME: moment
city
 city_id INTEGER PK: sequence
 city VARCHAR(50): city
 country_id INTEGER > country.country_id: key
 last_update DATETIME: moment
address
 address_id INTEGER PK: sequence
 address VARCHAR(50): address
 address2 VARCHAR(50): address_unit
 district VARCHAR(20): region
 city_id INTEGER > city.city_id: key
 postal_code VARCHAR(10): postal_code
 phone VARCHAR(20): phone
 location BLOB: bytes
 last_update DATETIME: moment
category
 category_id INTEGER PK: sequence
 name VARCHAR(25): category
 last_update DATETIME: moment
language
 language_id INTEGER PK: sequence
 name CHAR(20): language title
 last_update DATETIME: moment
store
 store_id INTEGER PK: sequence
 manager_staff_id INTEGER > staff.staff_id: key
 address_id INTEGER > address.address_id: key
 last_update DATETIME: moment
staff
 staff_id INTEGER PK: sequence
 first_name VARCHAR(45): first_name
 last_name VARCHAR(45): last_name
 address_id INTEGER > address.address_id: key
 picture BLOB: bytes
 email VARCHAR(50): email
 store_id INTEGER > store.store_id: key
 active BOOLEAN: boolean
 username VARCHAR(16): username
 password VARCHAR(40): password_hash
 last_update DATETIME: moment
customer
 customer_id INTEGER PK: sequence
 store_id INTEGER > store.store_id: key
 first_name VARCHAR(45): first_name
 last_name VARCHAR(45): last_name
 email VARCHAR(50): email
 address_id INTEGER > address.address_id: key
 active BOOLEAN: boolean
 create_date DATETIME: moment
 last_update DATETIME: later moment
film
 film_id INTEGER PK: sequence
 title VARCHAR(128): title
 description TEXT: words
 release_year INTEGER: number
 language_id INTEGER > language.language_id: key
 original_language_id INTEGER > language.language_id: key
 rental_duration INTEGER: number
 rental_rate DECIMAL(4,2): price
 length INTEGER: number
 replacement_cost DECIMAL(5,2): price
 rating VARCHAR(5) CHECK (rating IN ('G', 'PG', 'PG-13', 'R', 'NC-17')): list
 special_features VARCHAR(60): words title
 last_update DATETIME: moment
film_actor
 actor_id INTEGER > actor.actor_id: key
 film_id INTEGER > film.film_id: key
 last_update DATETIME: moment
film_category
 film_id INTEGER > film.film_id: key
 category_id INTEGER > category.category_id: key
 last_update DATETIME: moment
inventory
 inventory_id INTEGER PK: sequence
 film_id INTEGER > film.film_id: key
 store_id INTEGER > store.store_id: key
 last_update DATETIME: moment
rental
 rental_id INTEGER PK: sequence
 rental_date DATETIME: moment
 inventory_id INTEGER > inventory.inventory_id: key
 customer_id INTEGER > customer.customer_id: key
 return_date DATETIME: later
 staff_id INTEGER > staff.staff_id: key
 last_update DATETIME: later
payment
 payment_id INTEGER PK: sequence
 customer_id INTEGER > customer.customer_id: key
 staff_id INTEGER > staff.staff_id: key
 rental_id INTEGER > rental.rental_id: key
 amount DECIMAL(5,2): price
 payment_date DATETIME: moment
 last_update DATETIME: later moment`,
	"Northwind": `
categories
 category_id INTEGER PK: sequence
 category_name VARCHAR(15): category
 description TEXT: words
 picture BLOB: bytes
customers
 customer_id CHAR(5) PK: code pattern
 company_name VARCHAR(40): company
 contact_name VARCHAR(30): full_name
 contact_title VARCHAR(30): job_title
 address VARCHAR(60): address
 city VARCHAR(15): city
 region VARCHAR(15): region
 postal_code VARCHAR(10): postal_code
 country VARCHAR(15): country
 phone VARCHAR(24): phone
 fax VARCHAR(24): phone
employees
 employee_id INTEGER PK: sequence
 last_name VARCHAR(20): last_name
 first_name VARCHAR(10): first_name
 title VARCHAR(30): job_title
 title_of_courtesy VARCHAR(25): list
 birth_date DATE: date
 hire_date DATE: date
 address VARCHAR(60): address
 city VARCHAR(15): city
 region VARCHAR(15): region
 postal_code VARCHAR(10): postal_code
 country VARCHAR(15): country
 home_phone VARCHAR(24): phone
 extension VARCHAR(4): pattern
 photo BLOB: bytes
 notes TEXT: words
 reports_to INTEGER > employees.employee_id: key
 photo_path VARCHAR(255): url file_name
region
 region_id INTEGER PK: sequence
 region_description VARCHAR(60): region
territories
 territory_id VARCHAR(20) PK: postal_code pattern
 territory_description VARCHAR(60): city
 region_id INTEGER > region.region_id: key
employee_territories
 employee_id INTEGER > employees.employee_id: key
 territory_id VARCHAR(20) > territories.territory_id: key
suppliers
 supplier_id INTEGER PK: sequence
 company_name VARCHAR(40): company
 contact_name VARCHAR(30): full_name
 contact_title VARCHAR(30): job_title
 address VARCHAR(60): address
 city VARCHAR(15): city
 region VARCHAR(15): region
 postal_code VARCHAR(10): postal_code
 country VARCHAR(15): country
 phone VARCHAR(24): phone
 fax VARCHAR(24): phone
 homepage TEXT: url
shippers
 shipper_id INTEGER PK: sequence
 company_name VARCHAR(40): company
 phone VARCHAR(24): phone
products
 product_id INTEGER PK: sequence
 product_name VARCHAR(40): product
 supplier_id INTEGER > suppliers.supplier_id: key
 category_id INTEGER > categories.category_id: key
 quantity_per_unit VARCHAR(20): pattern
 unit_price DECIMAL(10,2): price
 units_in_stock SMALLINT: number
 units_on_order SMALLINT: number
 reorder_level SMALLINT: number
 discontinued BOOLEAN: boolean
orders
 order_id INTEGER PK: sequence
 customer_id CHAR(5) > customers.customer_id: key
 employee_id INTEGER > employees.employee_id: key
 order_date DATE: date
 required_date DATE: later
 shipped_date DATE: later
 ship_via INTEGER > shippers.shipper_id: key
 freight DECIMAL(10,2): price
 ship_name VARCHAR(40): full_name company
 ship_address VARCHAR(60): address
 ship_city VARCHAR(15): city
 ship_region VARCHAR(15): region
 ship_postal_code VARCHAR(10): postal_code
 ship_country VARCHAR(15): country
order_details
 order_id INTEGER > orders.order_id: key
 product_id INTEGER > products.product_id: key
 unit_price DECIMAL(10,2): price
 quantity SMALLINT: number
 discount REAL: number
us_states
 state_id INTEGER PK: sequence
 state_name VARCHAR(100): region
 state_abbr VARCHAR(2): region_code
 state_region VARCHAR(50): region`,
	"dev/seed.sql": `
customers
 id INTEGER PK: sequence
 external_id UUID: uuid
 name TEXT: full_name
 email TEXT: email
 active BOOLEAN: boolean
 profile JSON: json
 signed_up DATETIME: moment
 notes TEXT: words
products
 id INTEGER PK: sequence
 sku TEXT: sku
 name TEXT: product
 price DECIMAL(10,2): price
 weight_grams INTEGER: number
 thumbnail BLOB: bytes
orders
 id INTEGER PK: sequence
 customer_id INTEGER > customers.id: key
 status TEXT CHECK (status IN ('pending', 'paid')): list
 placed_at DATETIME: moment
 total DECIMAL(12,2): price
 shipped_on DATE: later
order_items
 order_id INTEGER > orders.id: key
 product_id INTEGER > products.id: key
 qty INTEGER: number
events
 id INTEGER PK: sequence
 at DATETIME: moment
 actor TEXT: username full_name
 action TEXT: list
 payload JSON: json`,
}

// TestGuess counts the columns whose guess is what a person would pick: nine in ten of each schema.
func TestGuess(t *testing.T) {
	for name, schema := range known {
		t.Run(name, func(t *testing.T) {
			var statements, tables, columns []string
			want := map[string][]string{}
			flush := func() {
				if len(columns) > 0 {
					statements = append(statements, "CREATE TABLE "+tables[len(tables)-1]+" ("+strings.Join(columns, ", ")+")")
				}
				columns = nil
			}
			for _, line := range strings.Split(strings.TrimSpace(schema), "\n") {
				if !strings.HasPrefix(line, " ") {
					flush()
					tables = append(tables, line)
					continue
				}
				at := strings.LastIndex(line, ":")
				definition, reference, points := strings.Cut(line[:at], " > ")
				definition = strings.Replace(definition, " PK", " PRIMARY KEY", 1)
				if points {
					definition += " REFERENCES " + strings.Replace(reference, ".", " (", 1) + ")"
				}
				columns = append(columns, definition)
				want[tables[len(tables)-1]+"."+strings.Fields(definition)[0]] = strings.Fields(line[at+1:])
			}
			flush()
			p := planOf(t, facts(t, lite(t, statements...)), recipe(20, tables...))
			for _, problem := range p.Problems() {
				t.Error(problem)
			}
			right, all := 0, 0
			for _, table := range p.Tables {
				for i, c := range table.Columns {
					all++
					if slices.Contains(want[table.Name+"."+c.Name], c.Guess.ID) {
						right++
						continue
					}
					t.Log(fmt.Sprintf("%s.%s %s is guessed %s: %q", table.Name, c.Name, c.Type, c.Guess.ID, table.Samples[0][i]))
				}
			}
			t.Logf("%d of %d are right", right, all)
			if right*10 < all*9 {
				t.Errorf("only %d of %d columns are guessed right", right, all)
			}
		})
	}
}
