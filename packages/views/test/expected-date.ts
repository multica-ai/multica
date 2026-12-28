// Billing dates are shown in the viewer's own time zone, so a midnight-UTC
// fixture reads as the previous calendar day anywhere behind UTC. Build the
// expected text with the same formatter instead of hard-coding the calendar day.
export function formatExpectedDate(iso: string): string {
  return new Intl.DateTimeFormat("en", { dateStyle: "medium" }).format(
    new Date(iso),
  );
}
