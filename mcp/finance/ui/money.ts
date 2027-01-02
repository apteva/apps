export function parseMoneyDecimal(input: string, currency?: string) {
  if (
    currency !== undefined &&
    (!/^[A-Z]{3}$/.test(currency) ||
      new Intl.NumberFormat("en", {
        style: "currency",
        currency,
      }).resolvedOptions().maximumFractionDigits !== 2)
  )
    throw Error("Choose a currency with two decimal places.");
  let s = input.trim();
  const neg = s.startsWith("-") || (s.startsWith("(") && s.endsWith(")"));
  if (s.startsWith("(") && s.endsWith(")")) s = s.slice(1, -1);
  else s = s.replace(/^[+-]/, "");
  if (/^\d{1,3}(,\d{3})+\.\d{1,2}$/.test(s)) s = s.replaceAll(",", "");
  else if (/^\d{1,3}(\.\d{3})+,\d{1,2}$/.test(s)) s = s.replaceAll(".", "");
  if (!/^(?:\d+([.,]\d{1,2})?|[.,]\d{1,2})$/.test(s))
    throw Error(
      "Enter an amount without grouping, with up to two decimal places.",
    );
  const [whole, fraction = ""] = s.split(/[.,]/);
  const value = Number(whole + fraction.padEnd(2, "0"));
  if (!Number.isSafeInteger(value))
    throw Error("Amount exceeds the supported range.");
  return neg ? -value : value;
}
