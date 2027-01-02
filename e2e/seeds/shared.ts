/** customers is the 120 rows every engine's customers table holds: five pages, every tenth note NULL. */
export const customers = Array.from({ length: 120 }, (_, n) => {
  const i = n + 1;
  return {
    name: `customer_${String(i).padStart(3, "0")}`,
    email: `customer${i}@example.com`,
    note: i % 10 === 0 ? null : `note ${i}`,
    active: i % 3 !== 0,
  };
});

/** referenced is a table whose row beta two rows of another reference, for a delete that takes them along. */
export const referenced = [
  "CREATE TABLE e2e_owners (id INT PRIMARY KEY, label VARCHAR(50) NOT NULL)",
  "CREATE TABLE e2e_owned (id INT PRIMARY KEY, owner_id INT NOT NULL, FOREIGN KEY (owner_id) REFERENCES e2e_owners (id))",
  "INSERT INTO e2e_owners VALUES (1, 'alpha'), (2, 'beta'), (3, 'gamma')",
  "INSERT INTO e2e_owned VALUES (1, 2), (2, 2), (3, 3), (4, 3)",
];

/**
 * uuidTables are a table keyed by 16 bytes the database makes, which the grid shows as \x and their hex, and one
 * two of whose rows reference its row beta: the referencing one first, for a drop.
 */
export const uuidTables = ["e2e_uuid_kids", "e2e_uuids"];

/** e2eTables are the tables the seeds make, and those a spec makes and drops, which one that fails leaves behind. */
export const e2eTables = [
  "e2e_owned",
  "e2e_owners",
  "e2e_customers",
  "e2e_editable",
  "e2e_keyless",
  "e2e_imports",
  "e2e_shaped",
  "e2e_reshaped",
  "e2e_made",
  "e2e_from_json",
  "e2e_from_file",
  "e2e_appended",
  "e2e_replaced",
  "e2e_triggered",
];
