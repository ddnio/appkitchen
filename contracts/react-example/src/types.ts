import type { DbRecord } from "@/lib/db";

export type Stage = "lead" | "talking" | "won";

// Stored shape (what db.add receives) vs. record shape (what db.list returns).
export type CustomerData = { name: string; company: string; stage: Stage; value: number };
export type Customer = DbRecord<CustomerData>;
export type ActivityData = { customer_id: string; note: string };
export type Activity = DbRecord<ActivityData>;

export const STAGES: { value: Stage; label: string; tone: "info" | "warning" | "success" }[] = [
  { value: "lead", label: "线索", tone: "info" },
  { value: "talking", label: "洽谈中", tone: "warning" },
  { value: "won", label: "已签约", tone: "success" },
];
