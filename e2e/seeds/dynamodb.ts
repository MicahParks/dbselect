import { customers } from "./shared";

/**
 * dynamodb sends one request of DynamoDB's JSON API to the compose DynamoDB Local, which reads the access key of its
 * signature and checks nothing else: Node has no DynamoDB client but AWS's SDK. A table that is not there is no
 * refusal where missing allows it.
 */
async function dynamodb(url: string, action: string, body: object, missing = false) {
  const u = new URL(url);
  const resp = await fetch(`http://${u.host}`, {
    method: "POST",
    headers: {
      "Content-Type": "application/x-amz-json-1.0",
      "X-Amz-Target": `DynamoDB_20120810.${action}`,
      Authorization: `AWS4-HMAC-SHA256 Credential=${u.username}/20261126/${u.searchParams.get("region")}/dynamodb/aws4_request, SignedHeaders=host, Signature=0`,
    },
    body: JSON.stringify(body),
  });
  const text = await resp.text();
  if (!resp.ok && !(missing && text.includes("ResourceNotFoundException"))) {
    throw new Error(`DynamoDB Local refused ${action}: ${resp.status} ${text}`);
  }
}

/**
 * seedDynamoDB makes DynamoDB's tables again, empty: the customers in one partition, so a scan reads them in their
 * sort key's order, a table to edit keyed by its id, and one whose 130th item alone holds a number in v, and seen.
 */
export async function seedDynamoDB(url: string) {
  for (const TableName of ["e2e_customers", "e2e_fields", "e2e_editable"]) {
    await dynamodb(url, "DeleteTable", { TableName }, true);
  }
  for (const TableName of ["e2e_customers", "e2e_fields"]) {
    await dynamodb(url, "CreateTable", {
      TableName,
      AttributeDefinitions: [
        { AttributeName: "group", AttributeType: "S" },
        { AttributeName: "id", AttributeType: "N" },
      ],
      KeySchema: [
        { AttributeName: "group", KeyType: "HASH" },
        { AttributeName: "id", KeyType: "RANGE" },
      ],
      BillingMode: "PAY_PER_REQUEST",
    });
  }
  await dynamodb(url, "CreateTable", {
    TableName: "e2e_editable",
    AttributeDefinitions: [{ AttributeName: "id", AttributeType: "S" }],
    KeySchema: [{ AttributeName: "id", KeyType: "HASH" }],
    BillingMode: "PAY_PER_REQUEST",
  });
  const items = customers.map((c, n) => ({
    group: { S: "all" },
    id: { N: String(n + 1) },
    name: { S: c.name },
    email: { S: c.email },
    ...(c.note === null ? {} : { note: { S: c.note } }),
    active: { BOOL: c.active },
  }));
  const fields = Array.from({ length: 130 }, (_, n) => ({
    group: { S: "all" },
    id: { N: String(n + 1) },
    ...(n < 129 ? { v: { S: "text" } } : { v: { N: "42" }, seen: { S: "late" } }),
  }));
  for (const [table, all] of Object.entries({ e2e_customers: items, e2e_fields: fields })) {
    for (let i = 0; i < all.length; i += 25) {
      await dynamodb(url, "BatchWriteItem", {
        RequestItems: { [table]: all.slice(i, i + 25).map((Item) => ({ PutRequest: { Item } })) },
      });
    }
  }
  await dynamodb(url, "BatchWriteItem", {
    RequestItems: {
      e2e_editable: [
        { PutRequest: { Item: { id: { S: "a" }, label: { S: "alpha" }, qty: { N: "1" } } } },
        { PutRequest: { Item: { id: { S: "b" }, label: { S: "beta" }, qty: { N: "2" } } } },
      ],
    },
  });
}
