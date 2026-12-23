/** Holds a mocked response until the test opens the gate, so the test decides how long a pending state lasts. */
export function createGate() {
  let open = () => {}
  const opened = new Promise<void>((resolve) => {
    open = resolve
  })
  return { opened, open }
}
