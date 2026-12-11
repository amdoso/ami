package astgo

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/amdoso/ami/pkg/protocol"
	"golang.org/x/tools/go/packages"
)

var httpMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true,
}

type funcRecord struct {
	pkg  *packages.Package
	file *ast.File
	decl *ast.FuncDecl
}

// ScanDir runs Go packages + AST + go/types analysis on a Go directory
// and returns normalized Amdoso EndpointSpec entries.
func ScanDir(dir string, changedFiles map[string]bool) ([]protocol.EndpointSpec, error) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Dir:  dir,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, fmt.Errorf("load go packages: %w", err)
	}

	// Collect all function/method declarations across loaded packages for handler lookup
	funcsByName := map[string]funcRecord{}
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok {
					funcsByName[fn.Name.Name] = funcRecord{pkg: pkg, file: f, decl: fn}
				}
			}
		}
	}

	endpoints := make([]protocol.EndpointSpec, 0)

	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			// Track router group prefixes & auth middleware within each function
			ast.Inspect(file, func(n ast.Node) bool {
				fn, ok := n.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					return true
				}
				groupPrefixes := map[string]string{}
				groupAuth := map[string]bool{}

				ast.Inspect(fn.Body, func(inner ast.Node) bool {
					// 0. Detect go-zero rest.Route composite literals:
					// {Method: http.MethodPost, Path: "/admin/api/v1/projects/create", Handler: adminAuditProtect(createProject(ctx))}
					if comp, ok := inner.(*ast.CompositeLit); ok {
						if ep, ok := parseGoZeroRoute(pkg, comp, dir, funcsByName, changedFiles); ok {
							endpoints = append(endpoints, ep)
							return false
						}
					}

					// Detect Gin/Echo group assignment: v1 := r.Group("/api/v1", JWTAuth())
					if assign, ok := inner.(*ast.AssignStmt); ok && len(assign.Lhs) == 1 && len(assign.Rhs) == 1 {
						if lhsIdent, ok := assign.Lhs[0].(*ast.Ident); ok {
							if call, ok := assign.Rhs[0].(*ast.CallExpr); ok {
								if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Group" && len(call.Args) >= 1 {
									parentName := identName(sel.X)
									prefix := groupPrefixes[parentName] + stringLit(call.Args[0])
									groupPrefixes[lhsIdent.Name] = prefix
									auth := groupAuth[parentName]
									for _, arg := range call.Args[1:] {
										if strings.Contains(strings.ToLower(exprName(arg)), "auth") || strings.Contains(strings.ToLower(exprName(arg)), "jwt") {
											auth = true
										}
									}
									groupAuth[lhsIdent.Name] = auth
								}
							}
						}
					}

					// Detect Chi route group: r.Route("/api/v2", func(api chi.Router) { ... })
					if call, ok := inner.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Route" && len(call.Args) == 2 {
							if fnLit, ok := call.Args[1].(*ast.FuncLit); ok && fnLit.Type.Params != nil && len(fnLit.Type.Params.List) > 0 && len(fnLit.Type.Params.List[0].Names) > 0 {
								paramName := fnLit.Type.Params.List[0].Names[0].Name
								parentName := identName(sel.X)
								groupPrefixes[paramName] = groupPrefixes[parentName] + stringLit(call.Args[0])
								groupAuth[paramName] = groupAuth[parentName]
							}
						}
					}

					// Detect route registration: v1.POST("/orders/batch", h.BatchCreate) or chi r.Get("/projects", h.ListProjects)
					if call, ok := inner.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
							method := strings.ToUpper(sel.Sel.Name)
							if httpMethods[method] && len(call.Args) >= 2 {
								recvName := identName(sel.X)
								routePath := joinURLPath(groupPrefixes[recvName], stringLit(call.Args[0]))
								if routePath == "" {
									return true
								}
								authReq := groupAuth[recvName]
								for _, arg := range call.Args[1 : len(call.Args)-1] {
									if strings.Contains(strings.ToLower(exprName(arg)), "auth") {
										authReq = true
									}
								}
								handlerArg := call.Args[len(call.Args)-1]
								handlerName := exprName(handlerArg)
								shortName := handlerName
								if idx := strings.LastIndex(shortName, "."); idx >= 0 {
									shortName = shortName[idx+1:]
								}

								pos := pkg.Fset.Position(call.Pos())
								relFile, _ := filepath.Rel(dir, pos.Filename)
								if relFile == "" {
									relFile = pos.Filename
								}

								ep := protocol.EndpointSpec{
									Action:      "UPSERT",
									Method:      method,
									Path:        routePath,
									OperationID: handlerName,
									Summary:     shortName,
									Auth: protocol.AuthSpec{
										Required: authReq,
									},
									Request:   protocol.RequestSpec{},
									Responses: map[string]protocol.ResponseSpec{},
									Source: protocol.SourceLocation{
										File: filepath.ToSlash(relFile),
										Line: pos.Line,
									},
								}
								if authReq {
									ep.Auth.Schemes = []string{"bearer"}
								}

								// Extract path params like :id
								pathParams := extractPathParams(routePath)
								if len(pathParams) > 0 {
									ep.Request.PathParams = map[string]any{
										"type":       "object",
										"properties": pathParams,
									}
								}

								// Enrich from handler function AST & go/types
								var handlerFile string
								var dtoFiles []string
								if rec, ok := funcsByName[shortName]; ok {
									hpos := rec.pkg.Fset.Position(rec.decl.Pos())
									if rf, err := filepath.Rel(dir, hpos.Filename); err == nil {
										handlerFile = filepath.ToSlash(rf)
										ep.Source.File = handlerFile
										ep.Source.Line = hpos.Line
									}
									parseDocComments(rec.decl.Doc, &ep)
									dtoFiles = inspectHandlerBody(rec.pkg, rec.decl, dir, &ep)
								}

								// Git Diff filter (if changedFiles non-empty, include if route file, handler file, or any referenced DTO file changed)
								if len(changedFiles) > 0 {
									matched := changedFiles[filepath.ToSlash(relFile)] || changedFiles[handlerFile]
									for _, df := range dtoFiles {
										if changedFiles[df] {
											matched = true
											break
										}
									}
									if !matched {
										return true
									}
								}

								endpoints = append(endpoints, ep)
							}
						}
					}
					return true
				})
				return false
			})
		}
	}
	return endpoints, nil
}

func parseDocComments(cg *ast.CommentGroup, ep *protocol.EndpointSpec) {
	if cg == nil {
		return
	}
	ext := map[string]any{}
	for _, c := range cg.List {
		line := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
		switch {
		case strings.HasPrefix(line, "@Summary"):
			ep.Summary = strings.TrimSpace(strings.TrimPrefix(line, "@Summary"))
		case strings.HasPrefix(line, "@Description"):
			ep.Description = strings.TrimSpace(strings.TrimPrefix(line, "@Description"))
		case strings.HasPrefix(line, "@Tags"):
			raw := strings.TrimSpace(strings.TrimPrefix(line, "@Tags"))
			for _, t := range strings.Split(raw, ",") {
				if t = strings.TrimSpace(t); t != "" {
					ep.Tags = append(ep.Tags, t)
				}
			}
		case strings.HasPrefix(line, "@Requirement"):
			ext["x-requirement"] = strings.TrimSpace(strings.TrimPrefix(line, "@Requirement"))
		case strings.HasPrefix(line, "@Auth"):
			ep.Auth.Required = true
			ep.Auth.Schemes = []string{"bearer"}
		}
	}
	if len(ext) > 0 {
		ep.Extensions = ext
	}
}

func inspectHandlerBody(pkg *packages.Package, fn *ast.FuncDecl, rootDir string, ep *protocol.EndpointSpec) []string {
	if fn.Body == nil || pkg.TypesInfo == nil {
		return nil
	}
	dtoFilesSet := map[string]bool{}
	recordTypeFile := func(t types.Type) {
		if named := unwrapNamed(t); named != nil {
			pos := pkg.Fset.Position(named.Obj().Pos())
			if pos.Filename != "" {
				if rel, err := filepath.Rel(rootDir, pos.Filename); err == nil {
					dtoFilesSet[filepath.ToSlash(rel)] = true
				}
			}
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := sel.Sel.Name
		switch name {
		case "ShouldBindJSON", "BindJSON", "Bind", "Decode":
			if len(call.Args) >= 1 {
				if tv, ok := pkg.TypesInfo.Types[call.Args[0]]; ok && tv.Type != nil {
					recordTypeFile(tv.Type)
					schema := typeToJSONSchema(tv.Type, map[string]bool{})
					ep.Request.Body = &protocol.BodySpec{
						ContentType: "application/json",
						Schema:      schema,
					}
				}
			}
		case "Parse", "ParseJsonBody", "ParseForm":
			// go-zero httpx.Parse(r, &req)
			if len(call.Args) >= 2 {
				if tv, ok := pkg.TypesInfo.Types[call.Args[1]]; ok && tv.Type != nil {
					recordTypeFile(tv.Type)
					schema := typeToJSONSchema(tv.Type, map[string]bool{})
					if ep.Method == "GET" || ep.Method == "DELETE" {
						ep.Request.QueryParams = schema
					} else {
						ep.Request.Body = &protocol.BodySpec{
							ContentType: "application/json",
							Schema:      schema,
						}
					}
				}
			}
		case "ShouldBindQuery", "BindQuery":
			if len(call.Args) >= 1 {
				if tv, ok := pkg.TypesInfo.Types[call.Args[0]]; ok && tv.Type != nil {
					recordTypeFile(tv.Type)
					ep.Request.QueryParams = typeToJSONSchema(tv.Type, map[string]bool{})
				}
			}
		case "JSON":
			if len(call.Args) >= 2 {
				if tv, ok := pkg.TypesInfo.Types[call.Args[1]]; ok && tv.Type != nil {
					recordTypeFile(tv.Type)
					schema := typeToJSONSchema(tv.Type, map[string]bool{})
					ep.Responses["200"] = protocol.ResponseSpec{
						Description: "OK",
						ContentType: "application/json",
						Schema:      schema,
					}
				}
			}
		case "OkJsonCtx", "OkJson", "WriteJsonCtx", "WriteJson":
			// go-zero httpx.OkJsonCtx(ctx, w, resp) or httpx.WriteJsonCtx(ctx, w, status, resp)
			argIdx := len(call.Args) - 1
			if argIdx >= 1 {
				if tv, ok := pkg.TypesInfo.Types[call.Args[argIdx]]; ok && tv.Type != nil {
					// Skip error response types so 200 OK holds the success schema
					if strings.Contains(strings.ToLower(tv.Type.String()), "errorresponse") {
						return true
					}
					recordTypeFile(tv.Type)
					schema := typeToJSONSchema(tv.Type, map[string]bool{})
					ep.Responses["200"] = protocol.ResponseSpec{
						Description: "OK",
						ContentType: "application/json",
						Schema:      schema,
					}
				}
			}
		}
		return true
	})

	out := make([]string, 0, len(dtoFilesSet))
	for f := range dtoFilesSet {
		out = append(out, f)
	}
	return out
}

func unwrapNamed(t types.Type) *types.Named {
	for {
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
			continue
		}
		if s, ok := t.(*types.Slice); ok {
			t = s.Elem()
			continue
		}
		break
	}
	n, _ := t.(*types.Named)
	return n
}

func typeToJSONSchema(t types.Type, seen map[string]bool) map[string]any {
	if t == nil {
		return map[string]any{"type": "object"}
	}
	if p, ok := t.(*types.Pointer); ok {
		return typeToJSONSchema(p.Elem(), seen)
	}
	if named, ok := t.(*types.Named); ok {
		fullName := named.String()
		if fullName == "time.Time" {
			return map[string]any{"type": "string", "format": "date-time"}
		}
		if seen[fullName] {
			return map[string]any{"type": "object", "description": "recursive ref " + named.Obj().Name()}
		}
		nextSeen := copySeen(seen)
		nextSeen[fullName] = true
		return typeToJSONSchema(named.Underlying(), nextSeen)
	}

	switch u := t.Underlying().(type) {
	case *types.Basic:
		info := u.Info()
		switch {
		case info&types.IsBoolean != 0:
			return map[string]any{"type": "boolean"}
		case info&types.IsInteger != 0:
			return map[string]any{"type": "integer"}
		case info&types.IsFloat != 0:
			return map[string]any{"type": "number"}
		default:
			return map[string]any{"type": "string"}
		}
	case *types.Slice:
		return map[string]any{
			"type":  "array",
			"items": typeToJSONSchema(u.Elem(), seen),
		}
	case *types.Map:
		return map[string]any{
			"type":                 "object",
			"additionalProperties": typeToJSONSchema(u.Elem(), seen),
		}
	case *types.Struct:
		props := map[string]any{}
		required := make([]string, 0)
		for i := 0; i < u.NumFields(); i++ {
			f := u.Field(i)
			if !f.Exported() {
				continue
			}
			tag := reflect.StructTag(u.Tag(i))
			jsonTag := tag.Get("json")
			if jsonTag == "-" {
				continue
			}
			fieldName := f.Name()
			if jsonTag != "" {
				parts := strings.Split(jsonTag, ",")
				if parts[0] != "" {
					fieldName = parts[0]
				}
			}
			// Embedded struct flattening
			if f.Embedded() && jsonTag == "" {
				sub := typeToJSONSchema(f.Type(), seen)
				if subProps, ok := sub["properties"].(map[string]any); ok {
					for k, v := range subProps {
						props[k] = v
					}
				}
				continue
			}

			propSchema := typeToJSONSchema(f.Type(), seen)
			if binding := tag.Get("binding"); binding != "" {
				for _, rule := range strings.Split(binding, ",") {
					rule = strings.TrimSpace(rule)
					if rule == "required" {
						required = append(required, fieldName)
					} else if strings.HasPrefix(rule, "oneof=") {
						vals := strings.Fields(strings.TrimPrefix(rule, "oneof="))
						if len(vals) > 0 {
							propSchema["enum"] = vals
						}
					}
				}
			}
			if ex := tag.Get("example"); ex != "" {
				propSchema["example"] = ex
			}
			if desc := tag.Get("desc"); desc != "" {
				propSchema["description"] = desc
			}
			props[fieldName] = propSchema
		}
		res := map[string]any{
			"type":       "object",
			"properties": props,
		}
		if len(required) > 0 {
			res["required"] = required
		}
		return res
	default:
		return map[string]any{"type": "object"}
	}
}

func copySeen(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func identName(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func exprName(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return exprName(v.X) + "." + v.Sel.Name
	case *ast.CallExpr:
		return exprName(v.Fun)
	default:
		return ""
	}
}

func stringLit(e ast.Expr) string {
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		return strings.Trim(lit.Value, "`\"")
	}
	return ""
}

func joinURLPath(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return strings.TrimRight(a, "/") + "/" + strings.TrimLeft(b, "/")
}

func extractPathParams(p string) map[string]any {
	out := map[string]any{}
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ":") && len(seg) > 1 {
			name := seg[1:]
			out[name] = map[string]any{"type": "string", "description": "path parameter " + name}
		}
	}
	return out
}

func resolveHTTPMethodExpr(e ast.Expr) string {
	if s := stringLit(e); s != "" {
		u := strings.ToUpper(s)
		if httpMethods[u] {
			return u
		}
	}
	name := exprName(e)
	switch name {
	case "http.MethodGet":
		return "GET"
	case "http.MethodPost":
		return "POST"
	case "http.MethodPut":
		return "PUT"
	case "http.MethodDelete":
		return "DELETE"
	case "http.MethodPatch":
		return "PATCH"
	case "http.MethodHead":
		return "HEAD"
	case "http.MethodOptions":
		return "OPTIONS"
	}
	return ""
}

func parseGoZeroRoute(
	pkg *packages.Package,
	comp *ast.CompositeLit,
	rootDir string,
	funcsByName map[string]funcRecord,
	changedFiles map[string]bool,
) (protocol.EndpointSpec, bool) {
	var method, routePath string
	var handlerExpr ast.Expr

	for _, elt := range comp.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key := identName(kv.Key)
		switch key {
		case "Method":
			method = resolveHTTPMethodExpr(kv.Value)
		case "Path":
			routePath = stringLit(kv.Value)
		case "Handler":
			handlerExpr = kv.Value
		}
	}
	if method == "" || routePath == "" || handlerExpr == nil {
		return protocol.EndpointSpec{}, false
	}

	// Unwrap middleware wrappers like protect(getCurrentUser(ctx)) / adminAuditProtect(createProject(ctx))
	authReq := false
	cur := handlerExpr
	for {
		call, ok := cur.(*ast.CallExpr)
		if !ok {
			break
		}
		fnName := strings.ToLower(exprName(call.Fun))
		if strings.Contains(fnName, "protect") || strings.Contains(fnName, "auth") || strings.Contains(fnName, "audit") || strings.Contains(fnName, "admin") {
			authReq = true
			if len(call.Args) >= 1 {
				cur = call.Args[len(call.Args)-1]
				continue
			}
		}
		break
	}

	handlerName := exprName(cur)
	shortName := handlerName
	if idx := strings.LastIndex(shortName, "."); idx >= 0 {
		shortName = shortName[idx+1:]
	}
	if shortName == "" {
		shortName = method + " " + routePath
	}

	pos := pkg.Fset.Position(comp.Pos())
	relFile, _ := filepath.Rel(rootDir, pos.Filename)
	if relFile == "" {
		relFile = pos.Filename
	}

	ep := protocol.EndpointSpec{
		Action:      "UPSERT",
		Method:      method,
		Path:        routePath,
		OperationID: shortName,
		Summary:     shortName,
		Tags:        inferTagsFromPath(routePath),
		Auth:        protocol.AuthSpec{Required: authReq},
		Request:     protocol.RequestSpec{},
		Responses:   map[string]protocol.ResponseSpec{},
		Source: protocol.SourceLocation{
			File: filepath.ToSlash(relFile),
			Line: pos.Line,
		},
	}
	if authReq {
		ep.Auth.Schemes = []string{"bearer"}
	}
	if pp := extractPathParams(routePath); len(pp) > 0 {
		ep.Request.PathParams = map[string]any{"type": "object", "properties": pp}
	}

	var handlerFile string
	var dtoFiles []string
	if fnLit, ok := cur.(*ast.FuncLit); ok && fnLit.Body != nil {
		dtoFiles = inspectHandlerBody(pkg, &ast.FuncDecl{Body: fnLit.Body}, rootDir, &ep)
	} else if rec, ok := funcsByName[shortName]; ok {
		hpos := rec.pkg.Fset.Position(rec.decl.Pos())
		if rf, err := filepath.Rel(rootDir, hpos.Filename); err == nil {
			handlerFile = filepath.ToSlash(rf)
			ep.Source.File = handlerFile
			ep.Source.Line = hpos.Line
		}
		parseDocComments(rec.decl.Doc, &ep)
		dtoFiles = inspectHandlerBody(rec.pkg, rec.decl, rootDir, &ep)
	}

	if len(changedFiles) > 0 {
		matched := changedFiles[filepath.ToSlash(relFile)] || changedFiles[handlerFile]
		for _, df := range dtoFiles {
			if changedFiles[df] {
				matched = true
				break
			}
		}
		if !matched {
			return protocol.EndpointSpec{}, false
		}
	}
	return ep, true
}

func inferTagsFromPath(p string) []string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for _, seg := range parts {
		if seg == "" || seg == "api" || seg == "v1" || seg == "v2" || seg == "admin" || seg == "internal" || strings.HasPrefix(seg, ":") {
			continue
		}
		return []string{seg}
	}
	return nil
}
