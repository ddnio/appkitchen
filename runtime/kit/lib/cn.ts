export type ClassValue = string | number | null | undefined | false | ClassValue[] | Record<string, unknown>;

/** Joins truthy class names. Accepts strings, arrays and `{ "class": condition }` maps. */
export function cn(...inputs: ClassValue[]): string {
  const out: string[] = [];
  const walk = (value: ClassValue): void => {
    if (!value) return;
    if (typeof value === "string" || typeof value === "number") {
      out.push(String(value));
    } else if (Array.isArray(value)) {
      value.forEach(walk);
    } else {
      for (const key in value) if (value[key]) out.push(key);
    }
  };
  inputs.forEach(walk);
  return out.join(" ");
}
