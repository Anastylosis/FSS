/** begin() returns a check that turns false once a newer request has begun, so a slow old answer is dropped. */
export function latestOnly() {
  let n = 0;
  return {
    begin(): () => boolean {
      const mine = ++n;
      return () => mine === n;
    },
    cancel() {
      n++;
    }
  };
}
