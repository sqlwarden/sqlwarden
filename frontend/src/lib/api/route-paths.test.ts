import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import { describe, expect, it } from 'vitest'

const apiDir = dirname(fileURLToPath(import.meta.url))
const srcDir = join(apiDir, '..', '..')
const webDir = join(srcDir, '../../internal/web')
const goldenPath = join(webDir, 'testdata/route_inventory.golden')

/** Stands for one path parameter, whatever its name. */
const PARAM = '{}'
const API_PREFIX = '/api/'
/** The senders that read whether ending database sessions is pending. */
const ACCESS_CHANGE_SENDERS = ['sendRecordUpdate', 'sendRemoval']

/** Registered routes as "METHOD /path" with their handler, from the table the Go tests keep equal to the router. */
function registeredRoutes(golden: string): Map<string, string> {
  const routes = golden
    .split('\n')
    .filter((line) => /^[A-Z]+\s+\//.test(line))
    .map((line): [string, string] => {
      const columns = line.trim().split(/\s+/)
      const [method, path] = columns
      const route = `${method} ${path.replace(/\{[^}]+\}/g, PARAM).replace(/(.)\/$/, '$1')}`
      return [route, columns[columns.length - 1]]
    })
  return new Map(routes)
}

/** Names of the Go handlers that can answer 202 because ending database sessions is pending. */
function handlersWithPendingSessions(goSource: string): Set<string> {
  const names = goSource
    .split(/^(?=func )/m)
    .filter((code) => /\b(writeAccessRemoved|writeChangedWithRevocation)\(|\.Pending\b/.test(code))
    .map((code) => /^func \(app \*application\) (\w+)\(/.exec(code)?.[1])
  return new Set(names.filter((name) => name !== undefined))
}

function calledFunction(node: ts.Node): string | undefined {
  return ts.isCallExpression(node) && ts.isIdentifier(node.expression)
    ? node.expression.text
    : undefined
}

function enclosingCall(node: ts.Node, names: string[]): ts.Node | undefined {
  return ts.findAncestor(node, (ancestor) => names.includes(calledFunction(ancestor) ?? ''))
}

/**
 * Compares every API call in one source file with the registered routes. A call
 * whose method or path cannot be read from the source is a problem too, so a
 * new way of building paths cannot escape the check.
 */
function checkSource(
  fileName: string,
  source: string,
  routes: Map<string, string>,
  pendingHandlers = new Set<string>(),
) {
  const file = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true)
  const problems: string[] = []
  const readPaths = new Set<ts.Node>()
  let calls = 0

  const report = (node: ts.Node, message: string) => {
    const { line } = file.getLineAndCharacterOfPosition(node.getStart())
    problems.push(`${fileName}:${line + 1}: ${message}`)
  }

  /** The value of a string expression with PARAM for unknown parts, or undefined if all of it is unknown. */
  const readPath = (node: ts.Expression): string | undefined => {
    if (ts.isStringLiteralLike(node)) {
      readPaths.add(node)
      return node.text
    }
    if (ts.isTemplateExpression(node)) {
      readPaths.add(node)
      return node.templateSpans.reduce(
        (path, span) => path + (readPath(span.expression) ?? PARAM) + span.literal.text,
        node.head.text,
      )
    }
    if (ts.isIdentifier(node)) {
      const initializer = findConst(node)
      return initializer && readPath(initializer)
    }
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
      const { text } = node.expression
      const helper = file.statements
        .filter(ts.isFunctionDeclaration)
        .find((statement) => statement.name?.text === text)
      const [body] = helper?.body?.statements ?? []
      return body && ts.isReturnStatement(body) && body.expression
        ? readPath(body.expression)
        : undefined
    }
    return undefined
  }

  const readMethod = (options: ts.Expression | undefined): string | undefined => {
    if (!options) return 'GET'
    if (!ts.isObjectLiteralExpression(options)) return undefined
    if (options.properties.some(ts.isSpreadAssignment)) return undefined
    const method = options.properties.find((property) => property.name?.getText() === 'method')
    if (!method) return 'GET'
    return ts.isPropertyAssignment(method) && ts.isStringLiteralLike(method.initializer)
      ? method.initializer.text
      : undefined
  }

  const visitCalls = (node: ts.Node) => {
    ts.forEachChild(node, visitCalls)
    if (!ts.isCallExpression(node)) return

    const callee = node.expression
    let method: string | undefined
    if (
      ts.isPropertyAccessExpression(callee) &&
      ts.isIdentifier(callee.expression) &&
      callee.expression.text === 'api'
    ) {
      method = callee.name.text.toUpperCase()
    } else if (ts.isIdentifier(callee) && ['apiRequest', 'fetch'].includes(callee.text)) {
      method = readMethod(node.arguments[1])
    } else {
      return
    }

    calls++
    const path = node.arguments.length > 0 ? readPath(node.arguments[0]) : undefined
    if (method === undefined || !path?.startsWith(API_PREFIX)) {
      report(node, `cannot read the method and path of ${callee.getText()}()`)
      return
    }
    const route = `${method} ${path.split('?')[0]}`
    const handler = routes.get(route)
    if (handler === undefined) report(node, `${route} is not a registered route`)
    else if (pendingHandlers.has(handler) && !enclosingCall(node, ACCESS_CHANGE_SENDERS)) {
      report(node, `${route} can leave database sessions open; send it with sendRemoval()`)
    }
  }

  const visitUnreadPaths = (node: ts.Node) => {
    const text = ts.isTemplateExpression(node)
      ? node.head.text
      : ts.isStringLiteralLike(node)
        ? node.text
        : ''
    if (text.startsWith(API_PREFIX) && !readPaths.has(node)) {
      report(node, `${node.getText()} is not used by a call this check recognizes`)
    }
    ts.forEachChild(node, visitUnreadPaths)
  }

  visitCalls(file)
  visitUnreadPaths(file)
  return { calls, problems }
}

/** The initializer of the nearest `const` with this name in an enclosing block. */
function findConst(name: ts.Identifier): ts.Expression | undefined {
  for (let scope: ts.Node = name.parent; scope; scope = scope.parent) {
    if (ts.isFunctionLike(scope)) {
      const shadowed = scope.parameters.some((parameter) => parameter.name.getText() === name.text)
      if (shadowed) return undefined
    }
    if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) continue
    for (const statement of scope.statements) {
      if (!ts.isVariableStatement(statement)) continue
      if (!(statement.declarationList.flags & ts.NodeFlags.Const)) continue
      const declaration = statement.declarationList.declarations.find(
        (candidate) => candidate.name.getText() === name.text,
      )
      if (declaration) return declaration.initializer
    }
  }
  return undefined
}

function productionFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return path === join(srcDir, 'test') ? [] : productionFiles(path)
    return /\.tsx?$/.test(entry.name) && !/\.test\.tsx?$/.test(entry.name) ? [path] : []
  })
}

/** Finds calls of the given API functions in a mutation that does not confirm with toastAccessChange(). */
function checkNotices(fileName: string, source: string, senders: Set<string>) {
  const file = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true)
  const problems: string[] = []
  const imported = new Set<string>()
  const visit = (node: ts.Node) => {
    if (ts.isImportSpecifier(node) && senders.has((node.propertyName ?? node.name).text)) {
      imported.add(node.name.text)
    }
    const name = calledFunction(node)
    if (name && imported.has(name)) {
      const mutation = enclosingCall(node, ['useMutation'])
      if (!mutation?.getText().includes('toastAccessChange(')) {
        problems.push(`${fileName}: ${name}() needs toastAccessChange() in the same mutation`)
      }
    }
    ts.forEachChild(node, visit)
  }
  visit(file)
  return problems
}

/** Names of the exported API functions that send with one of ACCESS_CHANGE_SENDERS. */
function accessChangeFunctions(source: string): string[] {
  const file = ts.createSourceFile('source.ts', source, ts.ScriptTarget.Latest, true)
  return file.statements
    .filter(ts.isFunctionDeclaration)
    .filter((statement) =>
      ACCESS_CHANGE_SENDERS.some((sender) => statement.body?.getText().includes(`${sender}(`)),
    )
    .flatMap((statement) => statement.name?.text ?? [])
}

function webSource(): string {
  return (
    readdirSync(webDir)
      .filter((name) => name.endsWith('.go') && !name.endsWith('_test.go'))
      // Defines the answer that the handlers use.
      .filter((name) => name !== 'session_revocation.go')
      .map((name) => readFileSync(join(webDir, name), 'utf-8'))
      .join('\n')
  )
}

describe('API paths used by the web client', () => {
  it('match registered routes, and report pending database sessions', () => {
    const routes = registeredRoutes(readFileSync(goldenPath, 'utf-8'))
    const pendingHandlers = handlersWithPendingSessions(webSource())
    expect([...pendingHandlers]).toEqual(expect.arrayContaining(['deleteOrg', 'updateRole']))
    expect([...routes.values()]).toEqual(expect.arrayContaining([...pendingHandlers]))
    // client.ts defines the wrappers, which take the path from their caller.
    const results = productionFiles(apiDir)
      .filter((path) => path !== join(apiDir, 'client.ts'))
      .map((path) =>
        checkSource(relative(srcDir, path), readFileSync(path, 'utf-8'), routes, pendingHandlers),
      )

    expect(results.flatMap((result) => result.problems)).toEqual([])
    expect(results.reduce((total, result) => total + result.calls, 0)).toBeGreaterThan(0)
  })

  it('are confirmed with the notice about database sessions that are still open', () => {
    const senders = new Set(
      productionFiles(join(apiDir, 'queries')).flatMap((path) =>
        accessChangeFunctions(readFileSync(path, 'utf-8')),
      ),
    )
    expect([...senders]).toEqual(expect.arrayContaining(['deleteOrganization', 'updateOrgRole']))
    const problems = productionFiles(srcDir)
      .filter((path) => !path.startsWith(join(apiDir, '/')))
      .flatMap((path) => checkNotices(relative(srcDir, path), readFileSync(path, 'utf-8'), senders))

    expect(problems).toEqual([])
  })

  it('stay in lib/api, where the check above reads them', () => {
    const offenders = productionFiles(srcDir)
      .filter((path) => !path.startsWith(join(apiDir, '/')))
      .filter((path) => /['"`]\/api\//.test(readFileSync(path, 'utf-8')))
      .map((path) => relative(srcDir, path))

    expect(offenders).toEqual([])
  })
})

describe('API path check', () => {
  const routes = registeredRoutes(
    [
      '# Generated',
      'METHOD  PATH  MIDDLEWARE  HANDLER',
      'GET     /api/v1/things/              -  list',
      'POST    /api/v1/things/              -  create',
      'GET     /api/v1/things/{id}          -  get',
      'PUT     /api/v1/things/{id}/content  -  save',
    ].join('\n'),
  )
  const base = 'function base(a: string) { return `/api/v1/${a}` }\n'

  it.each([
    ['a literal path', `api.get('/api/v1/things')`],
    ['a type argument and a query string', 'api.get<T>(`/api/v1/things/${id}?${params}`)'],
    [
      'a base path helper',
      'function base() { return `/api/v1/things` }\napi.get(`${base()}/${id}`)',
    ],
    ['a method option', `apiRequest('/api/v1/things', { method: 'POST', body })`],
    ['no method option', `fetch('/api/v1/things', { headers })`],
    [
      'a local path constant',
      "function f(id: string) { const url = `/api/v1/things/${id}/content`; return fetch(url, { method: 'PUT' }) }",
    ],
  ])('accepts %s', (_, source) => {
    expect(checkSource('sample.ts', source, routes)).toEqual({ calls: 1, problems: [] })
  })

  it.each([
    ['an unknown path', `api.get('/api/v1/other')`, 'GET /api/v1/other is not a registered route'],
    [
      'a method the path does not have',
      'api.delete(`/api/v1/things/${id}`)',
      'DELETE /api/v1/things/{} is not a registered route',
    ],
    [
      'a literal where the route has a parameter',
      `api.get('/api/v1/things/recent')`,
      'GET /api/v1/things/recent is not a registered route',
    ],
    [
      'a helper that hides a path segment',
      `${base}api.get(base('things'))`,
      'GET /api/v1/{} is not a registered route',
    ],
    ['a path from a parameter', 'function f(url: string) { return api.get(url) }', 'cannot read'],
    ['a computed method', `apiRequest('/api/v1/things', { method })`, 'cannot read'],
    ['spread options', `fetch('/api/v1/things', { ...options })`, 'cannot read'],
    ['a path used another way', `new EventSource('/api/v1/things')`, 'is not used by a call'],
  ])('rejects %s', (_, source, problem) => {
    const { problems } = checkSource('sample.ts', source, routes)
    expect(problems).toHaveLength(1)
    expect(problems[0]).toContain(problem)
  })

  it('rejects a removal that ignores pending database sessions', () => {
    const things = registeredRoutes('DELETE  /api/v1/things/{id}  -  deleteThing')
    const pending = handlersWithPendingSessions(
      'func (app *application) deleteThing(w W) {\n\tapp.writeAccessRemoved(w, r, s.Pending)\n}',
    )
    const plain = 'api.delete(`/api/v1/things/${id}`)'
    expect(checkSource('sample.ts', plain, things, pending).problems).toEqual([
      expect.stringContaining('can leave database sessions open'),
    ])
    const sent = `sendRemoval((options) => ${plain})`
    expect(checkSource('sample.ts', sent, things, pending).problems).toEqual([])
  })

  it('rejects a mutation that does not confirm with the notice', () => {
    const senders = new Set(['deleteThing'])
    const mutation = (toast: string) =>
      `import { deleteThing as send } from '#/lib/api/query'
      useMutation({ mutationFn: () => send(1), onSuccess: (r) => ${toast}('Deleted', r) })`
    expect(checkNotices('sample.ts', mutation('toast.success'), senders)).toHaveLength(1)
    expect(checkNotices('sample.ts', mutation('toastAccessChange'), senders)).toEqual([])
  })
})
