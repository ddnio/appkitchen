import { describe, expect, it } from "vitest";
import { extractEditableFields, isSeedRecord } from "./DataTab";

describe("extractEditableFields (Object.fromEntries key preservation)", () => {
  it("strips system keys including _origin while preserving own edge keys like __proto__ without prototype pollution", () => {
    const rec = JSON.parse(
      '{"id":"rec_1","_origin":"seed","created_at":"2026-11-28T00:00:00Z","updated_at":"2026-11-28T01:00:00Z","name":"Espresso","__proto__":{"role":"admin"},"constructor":"custom","toString":"label"}'
    ) as Record<string, unknown>;

    const extracted = extractEditableFields(rec);

    expect(Object.prototype.hasOwnProperty.call(extracted, "id")).toBe(false);
    expect(Object.prototype.hasOwnProperty.call(extracted, "_origin")).toBe(false);
    expect(Object.prototype.hasOwnProperty.call(extracted, "created_at")).toBe(false);
    expect(Object.prototype.hasOwnProperty.call(extracted, "updated_at")).toBe(false);

    expect(Object.prototype.hasOwnProperty.call(extracted, "name")).toBe(true);
    expect(extracted.name).toBe("Espresso");

    expect(Object.prototype.hasOwnProperty.call(extracted, "__proto__")).toBe(true);
    expect(Object.getOwnPropertyDescriptor(extracted, "__proto__")?.value).toEqual({
      role: "admin",
    });
    expect(Object.getPrototypeOf(extracted)).toBe(Object.prototype);
    expect(({} as Record<string, unknown>).role).toBeUndefined();

    expect(Object.prototype.hasOwnProperty.call(extracted, "constructor")).toBe(true);
    expect(extracted.constructor).toBe("custom");
    expect(Object.prototype.hasOwnProperty.call(extracted, "toString")).toBe(true);
    expect(extracted.toString).toBe("label");

    expect(JSON.stringify(extracted)).toContain('"__proto__":{"role":"admin"}');
  });
});

describe("isSeedRecord", () => {
  it("detects seed rows from _origin or fallback origin metadata", () => {
    expect(isSeedRecord({ id: "r1", _origin: "seed", name: "Latte" })).toBe(true);
    expect(isSeedRecord({ id: "r2", origin: "seed", name: "Mocha" })).toBe(true);
    expect(isSeedRecord({ id: "r3", _origin: "user", origin: "seed" })).toBe(false);
    expect(isSeedRecord({ id: "r4", _origin: "user", name: "Americano" })).toBe(false);
    expect(isSeedRecord({ id: "r5", name: "Flat White" })).toBe(false);
    expect(isSeedRecord(null)).toBe(false);
    expect(isSeedRecord(undefined)).toBe(false);
  });
});
