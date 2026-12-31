import { expect, test } from "vitest";

import { userOf, withLogin } from "./tools";

test.each([
  [
    "mongodb+srv://reader@c.example.com/app",
    "",
    "p@ss",
    "mongodb+srv://reader:p%40ss@c.example.com/app",
  ],
  ["mongodb://c.example.com/app", "ada", "x", "mongodb://ada:x@c.example.com/app"],
  [
    "mongodb://a.example.com:1,b.example.com:2/app?x=1",
    "",
    "",
    "mongodb://a.example.com:1,b.example.com:2/app?x=1",
  ],
  ["redis://c.example.com", "", "x", "redis://:x@c.example.com"],
  ["not a url", "ada", "x", "not a url"],
])("withLogin(%s)", (url, username, password, want) => {
  expect(withLogin(url, username, password)).toBe(want);
});

test("userOf reads the username before the host alone", () => {
  expect(userOf("mongodb://re%40der:x@c.example.com/app")).toBe("re@der");
  expect(userOf("mongodb://c.example.com/app?a=b@c")).toBe("");
});
