import { expect, test } from "bun:test";
import { countriesOfNumbers, countryOfNumber } from "./number-countries";

test("a number search starts from the countries of the project's own numbers", () => {
  expect(countriesOfNumbers(["+3725550100", "+33155501000", "+33155501001", "sip:desk", "1234"])).toEqual(["FR", "EE"]);
  expect(countriesOfNumbers([])).toEqual([]);
});

test("numbers under +1 are told apart", () => {
  expect(countryOfNumber("+12025550100")).toBe("US");
  expect(countryOfNumber("+14165550100")).toBe("CA");
  expect(countryOfNumber("+18095550100")).toBe("DO");
  expect(countryOfNumber("+447700900100")).toBe("GB");
});
