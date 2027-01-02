import { shortName } from './signInFlow'

export const identifier = (text: string) => shortName(text).replaceAll('-', '_')
export const keyword = (text: string) => <span className="font-medium text-primary">{text}</span>
/** Still to be filled in. */
export const blank = (text: string) => <span className="text-muted-foreground/70">{text}</span>
export const quoted = (text: string) => (
  <span className="text-emerald-700 dark:text-emerald-400">
    &apos;{text.replaceAll("'", "''")}&apos;
  </span>
)
export const hostLine = () => (
  <span className="text-muted-foreground">-- {window.location.host}</span>
)
