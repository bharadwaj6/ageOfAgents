import { expect, it } from "vitest";
import { parseSetCookie } from "./index.js";

const expires = (v: string) => parseSetCookie(`a=b; Expires=${v}`).expires?.toISOString();

it("accept", () => {
  expect(expires("Wed, 21 Oct 2015 07:28:00 GMT")).toBe("2015-10-21T07:28:00.000Z");
  expect(expires("Wed, 21 Oct 2015 07:28:00")).toBe("2015-10-21T07:28:00.000Z");
  expect(expires("Sun Nov  6 08:49:37 1994")).toBe("1994-11-06T08:49:37.000Z");
  expect(expires("Sunday, 06-Nov-94 08:49:37 GMT")).toBe("1994-11-06T08:49:37.000Z");
  for (const v of ["1", "2015", "Wed, 30 Feb 2015 07:28:00 GMT", "21 Oct 2015", "InvalidDate"]) {
    expect(expires(v), v).toBeUndefined();
  }
});
