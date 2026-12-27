/**
 * What the Sentry SDK may attach to events and traces on its own, shared by
 * the browser and Nitro configs.
 *
 * Since SDK 11 the default is to collect everything except values whose *key*
 * looks sensitive, and `sendDefaultPii` no longer exists. Request bodies are
 * sent whole, so without this the BFF's auth endpoints put emails and
 * passwords in Sentry in plain text. Everything that can carry user data is
 * therefore turned off explicitly. The user agent is the one header allowed:
 * it identifies the browser, not the person.
 */
export const sentryDataCollection = {
  userInfo: false,
  cookies: false,
  httpHeaders: { request: { allow: ['user-agent'] }, response: false },
  httpBodies: [],
  // Reset and verification links carry single-use tokens and emails.
  urlQueryParams: false,
  // Local variables of the auth handlers hold passwords and session tokens.
  stackFrameVariables: false,
}

/** Drops the query string and fragment of a URL or path; leaves any other text alone. */
function withoutQuery<T>(value: T): T | string {
  return typeof value === 'string' && /^(https?:\/|\/)/.test(value) ? value.replace(/[?#].*$/s, '') : value
}

/**
 * `beforeSendSpan` hook. `urlQueryParams: false` doesn't reach the attributes
 * the router and Nitro instrumentations add to spans (`query.token`,
 * `http.route` with its query string), which is where the single-use tokens of
 * the reset and verification links would still show up.
 */
export function stripSpanQuery<T extends { name?: string, attributes?: object }>(span: T): T {
  if (span.name) span.name = withoutQuery(span.name)
  const attributes = (span.attributes ?? {}) as Record<string, unknown>
  for (const [key, value] of Object.entries(attributes)) {
    if (/^(query|params)\.|(^|\.)query$/.test(key)) {
      // eslint-disable-next-line @typescript-eslint/no-dynamic-delete -- the attribute names come from the route's own query
      delete attributes[key]
    } else if (value && typeof value === 'object' && 'value' in value) {
      attributes[key] = { ...value, value: withoutQuery(value.value) }
    } else {
      attributes[key] = withoutQuery(value)
    }
  }
  return span
}

interface EventWithUrls {
  request?: { url?: string, query_string?: unknown }
  breadcrumbs?: { data?: Record<string, unknown> }[]
}

/**
 * The same for error events: the page URL and the navigation and fetch
 * breadcrumbs keep their query string whatever `urlQueryParams` says.
 */
export function stripEventQuery<T extends EventWithUrls>(event: T): T {
  if (event.request) {
    event.request.url = withoutQuery(event.request.url)
    delete event.request.query_string
  }
  for (const { data } of event.breadcrumbs ?? []) {
    for (const [key, value] of Object.entries(data ?? {})) data![key] = withoutQuery(value)
  }
  return event
}
