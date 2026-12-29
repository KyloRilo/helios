package eval

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

type Variable struct {
	Name        string         `hcl:"name,label"`
	Type        *hcl.Attribute `hcl:"type,optional"`
	Default     *hcl.Attribute `hcl:"default,optional"`
	Description string         `hcl:"description,optional"`
	Sensitive   bool           `hcl:"sensitive,optional"`
}

type variableBlock struct {
	Variables []Variable `hcl:"variable,block"`
	Remain    hcl.Body   `hcl:",remain"`
}

type localsBlock struct {
	Locals []localsEntry `hcl:"locals,block"`
	Remain hcl.Body      `hcl:",remain"`
}

type localsEntry struct {
	Attrs hcl.Body `hcl:",remain"`
}

type objectBlock struct {
	Objects []objectDef `hcl:"object,block"`
	Remain  hcl.Body    `hcl:",remain"`
}

type objectDef struct {
	Name    string         `hcl:"name,label"`
	ForEach *hcl.Attribute `hcl:"for_each,optional"`
	Source  *hcl.Attribute `hcl:"source,optional"`
	Body    *hcl.Attribute `hcl:"body,optional"`
}

func Functions() map[string]function.Function {
	return map[string]function.Function{
		"format":     stdlib.FormatFunc,
		"join":       stdlib.JoinFunc,
		"upper":      stdlib.UpperFunc,
		"lower":      stdlib.LowerFunc,
		"replace":    stdlib.ReplaceFunc,
		"split":      stdlib.SplitFunc,
		"trimspace":  stdlib.TrimSpaceFunc,
		"substr":     stdlib.SubstrFunc,
		"strlen":     stdlib.StrlenFunc,
		"concat":     stdlib.ConcatFunc,
		"coalesce":   stdlib.CoalesceFunc,
		"lookup":     lookupFunc,
		"range":      rangeFunc,
		"jsonencode": stdlib.JSONEncodeFunc,
		"toset":      stdlib.MakeToFunc(cty.Set(cty.DynamicPseudoType)),
	}
}

var lookupFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "map", Type: cty.DynamicPseudoType},
		{Name: "key", Type: cty.String},
		{Name: "default", Type: cty.DynamicPseudoType},
	},
	Type: function.StaticReturnType(cty.DynamicPseudoType),
	Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
		mapVal := args[0]
		key := args[1].AsString()
		def := args[2]

		if !mapVal.Type().IsObjectType() && !mapVal.Type().IsMapType() {
			return def, nil
		}

		if mapVal.Type().IsObjectType() {
			if mapVal.Type().HasAttribute(key) {
				return mapVal.GetAttr(key), nil
			}
			return def, nil
		}

		idx := cty.StringVal(key)
		if mapVal.HasIndex(idx).True() {
			return mapVal.Index(idx), nil
		}
		return def, nil
	},
})

var rangeFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "count", Type: cty.Number},
	},
	Type: function.StaticReturnType(cty.List(cty.Number)),
	Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
		n, _ := args[0].AsBigFloat().Int64()
		if n <= 0 {
			return cty.ListValEmpty(cty.Number), nil
		}
		vals := make([]cty.Value, n)
		for i := int64(0); i < n; i++ {
			vals[i] = cty.NumberIntVal(i)
		}
		return cty.ListVal(vals), nil
	},
})

func BuildEvalContext(src []byte, filename string, overrides ...map[string]cty.Value) (*hcl.EvalContext, hcl.Body, error) {
	result, err := BuildEvalContextStructured(src, filename, overrides...)
	if result == nil {
		return nil, nil, err
	}
	return result.Context, result.Remain, err
}

func BuildFileEvalContext(path string, src []byte, overrides ...map[string]cty.Value) (*hcl.EvalContext, error) {
	result, err := BuildEvalContextStructured(src, path, overrides...)
	if result == nil {
		return nil, err
	}
	return result.Context, err
}

// BuildEvalContextStructured is the single shared variable/local/object/
// dynamic/secret evaluation pipeline. BuildEvalContext and
// BuildFileEvalContext remain as compatibility wrappers.
func BuildEvalContextStructured(src []byte, filename string, overrides ...map[string]cty.Value) (*EvalResult, error) {
	file, diags := hclsyntax.ParseConfig(src, filename, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("parse error: %s", diags.Error())
	}

	var merged map[string]cty.Value
	if len(overrides) > 0 {
		merged = mergeOverrides(overrides)
	}

	vars, remainAfterVars, err := extractVariables(file.Body)
	if err != nil {
		return nil, err
	}

	ctx := &hcl.EvalContext{
		Variables: map[string]cty.Value{},
		Functions: Functions(),
	}

	sensitive := map[string]sensitiveVar{}
	varNamespace := map[string]cty.Value{}
	for _, v := range vars {
		val, err := resolveVariable(v, ctx, merged)
		if err != nil {
			return nil, fmt.Errorf("variable %q: %s", v.Name, err)
		}
		if v.Sensitive {
			sensitive[v.Name] = sensitiveVar{value: val}
			continue
		}
		// Sensitive values are deliberately omitted from the general var
		// namespace. The evaluator-owned sensitive map is the only path from a
		// sensitive variable into secret.value, so dynamic traversal and
		// whole-object functions cannot observe them.
		varNamespace[v.Name] = val
	}
	ctx.Variables["var"] = cty.ObjectVal(safeObject(varNamespace))

	if err := validateSensitiveUses(remainAfterVars, sensitive); err != nil {
		return nil, err
	}

	locals, remainAfterLocals, err := extractLocals(remainAfterVars, ctx)
	if err != nil {
		return nil, err
	}
	ctx.Variables["local"] = cty.ObjectVal(safeObject(locals))

	manifestDir := filepath.Dir(filename)
	objects, remainAfterObjects, err := extractObjects(remainAfterLocals, ctx, manifestDir)
	if err != nil {
		return nil, fmt.Errorf("extracting objects: %s", err)
	}
	ctx.Variables["object"] = cty.ObjectVal(safeObject(objects))

	instances, sensitiveInputs, err := extractSecretsFromClusterBodies(remainAfterObjects, ctx, sensitive)
	if err != nil {
		return nil, err
	}
	ctx.Variables["secret"] = buildSecretNamespace(instances, false)

	if err := validateSensitiveUses(remainAfterObjects, sensitive); err != nil {
		return nil, err
	}

	validationResult := &EvalResult{instances: instances}
	// Validate traversal identity before dynamic expansion can materialize
	// mixed each/secret expressions into literals.
	if err := validationResult.ValidateStaticSecretReferences(remainAfterObjects); err != nil {
		return nil, err
	}

	if err := expandDynamicBlocks(remainAfterObjects, ctx); err != nil {
		return nil, fmt.Errorf("expanding dynamic blocks: %s", err)
	}

	resources := extractResourceRefs(remainAfterObjects)
	for nsName, ns := range resources {
		ctx.Variables[nsName] = cty.ObjectVal(safeObject(ns))
	}

	if err := validationResult.ValidateSecretReferences(remainAfterObjects); err != nil {
		return nil, err
	}

	warnings := collectLegacySecretWarnings(remainAfterObjects)

	declarations := []SecretDeclaration{}
	for _, cluster := range sortedClusterNames(instances) {
		declarations = append(declarations, declarationsForInstances(instances[cluster])...)
	}

	return &EvalResult{
		Context:         ctx,
		Remain:          remainAfterObjects,
		Secrets:         declarations,
		SensitiveInputs: sensitiveInputs,
		SecretInputs:    sensitiveInputs,
		Warnings:        warnings,
		instances:       instances,
		bindings:        map[string]map[string]ServiceSecretRefs{},
	}, nil
}

func extractVariables(body hcl.Body) ([]Variable, hcl.Body, error) {
	var vb variableBlock
	diags := gohcl.DecodeBody(body, nil, &vb)
	if diags.HasErrors() {
		return nil, nil, fmt.Errorf("decoding variables: %s", diags.Error())
	}
	return vb.Variables, vb.Remain, nil
}

func resolveVariable(v Variable, ctx *hcl.EvalContext, overrides map[string]cty.Value) (cty.Value, error) {
	if overrides != nil {
		if val, ok := overrides[v.Name]; ok {
			return val, nil
		}
	}

	if v.Default == nil {
		return cty.NilVal, fmt.Errorf("variable %q has no default value and no value was provided", v.Name)
	}

	val, diags := v.Default.Expr.Value(ctx)
	if diags.HasErrors() {
		return cty.NilVal, fmt.Errorf("evaluating default for %q: %s", v.Name, diags.Error())
	}
	return val, nil
}

func resolveVariables(vars []Variable, ctx *hcl.EvalContext, overrides map[string]cty.Value) (map[string]cty.Value, map[string]sensitiveVar, error) {
	values := map[string]cty.Value{}
	sensitive := map[string]sensitiveVar{}
	for _, v := range vars {
		val, err := resolveVariable(v, ctx, overrides)
		if err != nil {
			return nil, nil, fmt.Errorf("variable %q: %s", v.Name, err)
		}
		values[v.Name] = val
		if v.Sensitive {
			sensitive[v.Name] = sensitiveVar{value: val}
		}
	}
	return values, sensitive, nil
}

func mergeOverrides(maps []map[string]cty.Value) map[string]cty.Value {
	merged := map[string]cty.Value{}
	for _, m := range maps {
		for k, v := range m {
			merged[k] = v
		}
	}
	return merged
}

func CollectEnvVars() map[string]cty.Value {
	vars := map[string]cty.Value{}
	for _, env := range os.Environ() {
		k, v, ok := strings.Cut(env, "=")
		if !ok {
			continue
		}
		name, found := strings.CutPrefix(k, "HE_VAR_")
		if !found {
			continue
		}
		vars[strings.ToLower(name)] = cty.StringVal(v)
	}
	return vars
}

func LoadVarFile(path string) (map[string]cty.Value, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading var file %s: %w", path, err)
	}

	file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("parsing var file %s: %s", path, diags.Error())
	}

	attrs, diags := file.Body.JustAttributes()
	if diags.HasErrors() {
		return nil, fmt.Errorf("reading var file attributes %s: %s", path, diags.Error())
	}

	ctx := &hcl.EvalContext{Functions: Functions()}
	vars := map[string]cty.Value{}
	for name, attr := range attrs {
		val, valDiags := attr.Expr.Value(ctx)
		if valDiags.HasErrors() {
			return nil, fmt.Errorf("evaluating %q in %s: %s", name, path, valDiags.Error())
		}
		vars[name] = val
	}
	return vars, nil
}

func extractLocals(body hcl.Body, ctx *hcl.EvalContext) (map[string]cty.Value, hcl.Body, error) {
	var lb localsBlock
	diags := gohcl.DecodeBody(body, nil, &lb)
	if diags.HasErrors() {
		return nil, nil, fmt.Errorf("decoding locals: %s", diags.Error())
	}

	allAttrs := map[string]*hcl.Attribute{}
	for _, entry := range lb.Locals {
		attrs, diags := entry.Attrs.JustAttributes()
		if diags.HasErrors() {
			return nil, nil, fmt.Errorf("reading locals attributes: %s", diags.Error())
		}
		for name, attr := range attrs {
			allAttrs[name] = attr
		}
	}

	ordered := sortLocalsByDeps(allAttrs)

	locals := map[string]cty.Value{}
	for _, name := range ordered {
		attr := allAttrs[name]
		localCtx := ctx.NewChild()
		localCtx.Variables = map[string]cty.Value{
			"var":   ctx.Variables["var"],
			"local": cty.ObjectVal(safeObject(locals)),
		}
		localCtx.Functions = ctx.Functions

		val, diags := attr.Expr.Value(localCtx)
		if diags.HasErrors() {
			return nil, nil, fmt.Errorf("evaluating local %q: %s", name, diags.Error())
		}
		locals[name] = val
	}

	return locals, lb.Remain, nil
}

func extractObjects(body hcl.Body, ctx *hcl.EvalContext, manifestDir string) (map[string]cty.Value, hcl.Body, error) {
	var ob objectBlock
	diags := gohcl.DecodeBody(body, nil, &ob)
	if diags.HasErrors() {
		return nil, nil, fmt.Errorf("decoding objects: %s", diags.Error())
	}

	objects := map[string]cty.Value{}

	for _, obj := range ob.Objects {
		hasSource := obj.Source != nil
		hasBody := obj.Body != nil
		if hasSource == hasBody {
			return nil, nil, fmt.Errorf("object %q must have exactly one of source or body", obj.Name)
		}

		if obj.ForEach != nil {
			forEachVal, valDiags := obj.ForEach.Expr.Value(ctx)
			if valDiags.HasErrors() {
				return nil, nil, fmt.Errorf("evaluating for_each in object %q: %s", obj.Name, valDiags.Error())
			}

			keys, values := iterateForEach(forEachVal)
			var items []cty.Value

			for i, key := range keys {
				val := values[i]
				iterCtx := ctx.NewChild()
				iterCtx.Variables = map[string]cty.Value{
					"var":   ctx.Variables["var"],
					"local": ctx.Variables["local"],
					"each": cty.ObjectVal(map[string]cty.Value{
						"key":   key,
						"value": val,
					}),
				}
				iterCtx.Functions = ctx.Functions

				path, err := resolveObjectPath(obj, iterCtx, manifestDir, fmt.Sprintf("%s-%d", obj.Name, i))
				if err != nil {
					return nil, nil, fmt.Errorf("object %q iteration %d: %w", obj.Name, i, err)
				}
				items = append(items, cty.ObjectVal(map[string]cty.Value{
					"path": cty.StringVal(path),
				}))
			}

			if len(items) == 0 {
				objects[obj.Name] = cty.EmptyTupleVal
			} else {
				objects[obj.Name] = cty.TupleVal(items)
			}
		} else {
			path, err := resolveObjectPath(obj, ctx, manifestDir, obj.Name)
			if err != nil {
				return nil, nil, fmt.Errorf("object %q: %w", obj.Name, err)
			}
			objects[obj.Name] = cty.ObjectVal(map[string]cty.Value{
				"path": cty.StringVal(path),
			})
		}
	}

	return objects, ob.Remain, nil
}

func resolveObjectPath(obj objectDef, ctx *hcl.EvalContext, manifestDir, tmpName string) (string, error) {
	if obj.Source != nil {
		val, diags := obj.Source.Expr.Value(ctx)
		if diags.HasErrors() {
			return "", fmt.Errorf("evaluating source: %s", diags.Error())
		}
		p := val.AsString()
		if !filepath.IsAbs(p) {
			p = filepath.Join(manifestDir, p)
		}
		return p, nil
	}

	val, diags := obj.Body.Expr.Value(ctx)
	if diags.HasErrors() {
		return "", fmt.Errorf("evaluating body: %s", diags.Error())
	}
	return writeObjectTempFile(tmpName, val.AsString())
}

func writeObjectTempFile(name, content string) (string, error) {
	tmpDir := filepath.Join(".helios", "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", fmt.Errorf("creating temp dir: %w", err)
	}

	target := filepath.Join(tmpDir, name)
	tmp, err := os.CreateTemp(tmpDir, ".tmp-*")
	if err != nil {
		return "", fmt.Errorf("creating temp file: %w", err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		_ = tmp.Close()
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.WriteString(content); err != nil {
		return "", fmt.Errorf("writing temp file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		return "", fmt.Errorf("setting temp file mode: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("closing temp file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return "", fmt.Errorf("replacing temp file: %w", err)
	}
	renamed = true
	return target, nil
}

func expandDynamicBlocks(body hcl.Body, ctx *hcl.EvalContext) error {
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	return expandDynamic(syntaxBody, ctx)
}

func expandDynamic(body *hclsyntax.Body, ctx *hcl.EvalContext) error {
	var newBlocks []*hclsyntax.Block

	for _, block := range body.Blocks {
		if block.Type != "dynamic" || len(block.Labels) == 0 {
			if block.Body != nil {
				if err := expandDynamic(block.Body, ctx); err != nil {
					return err
				}
			}
			newBlocks = append(newBlocks, block)
			continue
		}

		expanded, err := expandSingleDynamic(block, ctx)
		if err != nil {
			return err
		}
		newBlocks = append(newBlocks, expanded...)
	}

	body.Blocks = newBlocks
	return nil
}

func expandSingleDynamic(block *hclsyntax.Block, ctx *hcl.EvalContext) ([]*hclsyntax.Block, error) {
	targetType := block.Labels[0]

	forEachAttr, ok := block.Body.Attributes["for_each"]
	if !ok {
		return nil, fmt.Errorf("dynamic %q block missing for_each attribute", targetType)
	}
	if err := rejectSecretTraversal(forEachAttr.Expr); err != nil {
		return nil, fmt.Errorf("dynamic %q for_each: %w", targetType, err)
	}
	forEachVal, diags := forEachAttr.Expr.Value(ctx)
	if diags.HasErrors() {
		return nil, fmt.Errorf("evaluating for_each in dynamic %q: %s", targetType, diags.Error())
	}
	if containsCapsule(forEachVal) {
		return nil, fmt.Errorf("dynamic %q for_each may not use secret references", targetType)
	}

	var contentBlock *hclsyntax.Block
	for _, b := range block.Body.Blocks {
		if b.Type == "content" {
			contentBlock = b
			break
		}
	}
	if contentBlock == nil {
		return nil, fmt.Errorf("dynamic %q block missing content block", targetType)
	}
	if err := validateDynamicContentSecretRefs(targetType, contentBlock.Body); err != nil {
		return nil, err
	}

	labelsAttr := block.Body.Attributes["labels"]
	if labelsAttr != nil {
		if err := rejectSecretTraversal(labelsAttr.Expr); err != nil {
			return nil, fmt.Errorf("dynamic %q labels: %w", targetType, err)
		}
	}

	keys, values := iterateForEach(forEachVal)
	var result []*hclsyntax.Block

	for i, key := range keys {
		val := values[i]
		if containsCapsule(val) {
			return nil, fmt.Errorf("dynamic %q for_each may not use secret references", targetType)
		}

		iterCtx := ctx.NewChild()
		iterVars := make(map[string]cty.Value, len(ctx.Variables)+1)
		for name, value := range ctx.Variables {
			iterVars[name] = value
		}
		iterVars["each"] = cty.ObjectVal(map[string]cty.Value{
			"key":   key,
			"value": val,
		})
		iterCtx.Variables = iterVars
		iterCtx.Functions = ctx.Functions

		var labels []string
		if labelsAttr != nil {
			labelsVal, diags := labelsAttr.Expr.Value(iterCtx)
			if diags.HasErrors() {
				return nil, fmt.Errorf("evaluating labels in dynamic %q: %s", targetType, diags.Error())
			}
			if !labelsVal.IsKnown() || labelsVal.IsNull() || !(labelsVal.Type().IsListType() || labelsVal.Type().IsSetType() || labelsVal.Type().IsTupleType()) {
				return nil, fmt.Errorf("dynamic %q labels must be a list of strings", targetType)
			}
			for it := labelsVal.ElementIterator(); it.Next(); {
				_, lv := it.Element()
				if !lv.IsKnown() || lv.IsNull() || lv.Type() != cty.String {
					return nil, fmt.Errorf("dynamic %q labels must be a list of strings", targetType)
				}
				labels = append(labels, lv.AsString())
			}
		} else if val.Type() == cty.String {
			labels = []string{val.AsString()}
		} else {
			n, _ := key.AsBigFloat().Int64()
			labels = []string{fmt.Sprintf("%s-%d", targetType, n)}
		}

		newBody := cloneBodyForIteration(contentBlock.Body, iterCtx)

		expanded := &hclsyntax.Block{
			Type:   targetType,
			Labels: labels,
			Body:   newBody,
		}
		result = append(result, expanded)
	}

	return result, nil
}

func validateDynamicContentSecretRefs(targetType string, body *hclsyntax.Body) error {
	for name, attr := range body.Attributes {
		allowedSink := targetType == "service" && name == "environment"
		if err := validateDynamicAttributeSecretUse(attr.Expr, allowedSink); err != nil {
			return fmt.Errorf("dynamic %q %s: %w", targetType, name, err)
		}
	}
	for _, block := range body.Blocks {
		if targetType == "service" && block.Type == "build" {
			for name, attr := range block.Body.Attributes {
				allowedSink := name == "args"
				if err := validateDynamicAttributeSecretUse(attr.Expr, allowedSink); err != nil {
					return fmt.Errorf("dynamic %q build %s: %w", targetType, name, err)
				}
			}
			continue
		}
		if err := validateDynamicNestedSecretRefs(block.Body); err != nil {
			return fmt.Errorf("dynamic %q %s: %w", targetType, block.Type, err)
		}
	}
	return nil
}

func validateDynamicAttributeSecretUse(expr hcl.Expression, allowedSink bool) error {
	hasSecret := exprReferencesVar(expr, "secret")
	crossCluster := false
	for _, traversal := range expr.Variables() {
		if traversal.RootName() == "cluster" {
			for _, step := range traversal[1:] {
				if attr, ok := step.(hcl.TraverseAttr); ok && attr.Name == "secret" {
					crossCluster = true
				}
			}
		}
	}
	if crossCluster {
		return fmt.Errorf("cross-cluster secret references are not allowed")
	}
	if !hasSecret {
		return nil
	}
	if !allowedSink {
		return fmt.Errorf("secret references are not allowed here")
	}
	// Allowed sinks may combine each.* with a direct reference (for example
	// an env map with a name from each.key and a secret value). Binding
	// validates the final capsule/string shape after expansion.
	return nil
}

func validateDynamicNestedSecretRefs(body *hclsyntax.Body) error {
	for _, attr := range body.Attributes {
		if err := rejectSecretTraversal(attr.Expr); err != nil {
			return err
		}
	}
	for _, block := range body.Blocks {
		if err := validateDynamicNestedSecretRefs(block.Body); err != nil {
			return err
		}
	}
	return nil
}

func iterateForEach(val cty.Value) ([]cty.Value, []cty.Value) {
	var keys, values []cty.Value

	ty := val.Type()
	switch {
	case ty.IsListType() || ty.IsTupleType() || ty.IsSetType():
		i := int64(0)
		for it := val.ElementIterator(); it.Next(); {
			_, v := it.Element()
			keys = append(keys, cty.NumberIntVal(i))
			values = append(values, v)
			i++
		}
	case ty.IsMapType() || ty.IsObjectType():
		for it := val.ElementIterator(); it.Next(); {
			k, v := it.Element()
			keys = append(keys, k)
			values = append(values, v)
		}
	case ty == cty.Number:
		n, _ := val.AsBigFloat().Int64()
		for i := int64(0); i < n; i++ {
			keys = append(keys, cty.NumberIntVal(i))
			values = append(values, cty.NumberIntVal(i))
		}
	}

	return keys, values
}

func cloneBodyForIteration(body *hclsyntax.Body, iterCtx *hcl.EvalContext) *hclsyntax.Body {
	newBody := &hclsyntax.Body{
		Attributes: make(hclsyntax.Attributes, len(body.Attributes)),
		SrcRange:   body.SrcRange,
		EndRange:   body.EndRange,
	}

	for name, attr := range body.Attributes {
		if exprReferencesVar(attr.Expr, "each") {
			val, diags := attr.Expr.Value(iterCtx)
			if !diags.HasErrors() {
				newBody.Attributes[name] = &hclsyntax.Attribute{
					Name:        name,
					Expr:        &hclsyntax.LiteralValueExpr{Val: val, SrcRange: attr.SrcRange},
					SrcRange:    attr.SrcRange,
					NameRange:   attr.NameRange,
					EqualsRange: attr.EqualsRange,
				}
			} else {
				newBody.Attributes[name] = attr
			}
		} else {
			newBody.Attributes[name] = attr
		}
	}

	for _, blk := range body.Blocks {
		newBlk := &hclsyntax.Block{
			Type:      blk.Type,
			Labels:    blk.Labels,
			Body:      cloneBodyForIteration(blk.Body, iterCtx),
			TypeRange: blk.TypeRange,
		}
		newBody.Blocks = append(newBody.Blocks, newBlk)
	}

	return newBody
}

func exprReferencesVar(expr hcl.Expression, name string) bool {
	for _, traversal := range expr.Variables() {
		if traversal.RootName() == name {
			return true
		}
	}
	return false
}

var resourceBlockTypes = []string{"service", "cluster"}

func extractResourceRefs(body hcl.Body) map[string]map[string]cty.Value {
	resources := map[string]map[string]cty.Value{}

	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return resources
	}

	collectBlocks(syntaxBody, resources)
	return resources
}

func collectBlocks(body *hclsyntax.Body, resources map[string]map[string]cty.Value) {
	for _, block := range body.Blocks {
		isResource := false
		for _, rt := range resourceBlockTypes {
			if block.Type == rt {
				isResource = true
				break
			}
		}

		if isResource && len(block.Labels) > 0 {
			name := block.Labels[0]
			if resources[block.Type] == nil {
				resources[block.Type] = map[string]cty.Value{}
			}
			resources[block.Type][name] = cty.StringVal(name)
		}

		if block.Body != nil {
			collectBlocks(block.Body, resources)
		}
	}
}

func sortLocalsByDeps(attrs map[string]*hcl.Attribute) []string {
	names := make([]string, 0, len(attrs))
	for name := range attrs {
		names = append(names, name)
	}
	sort.Strings(names)

	deps := map[string][]string{}
	for name, attr := range attrs {
		var localDeps []string
		for _, traversal := range attr.Expr.Variables() {
			if traversal.RootName() == "local" && len(traversal) > 1 {
				if step, ok := traversal[1].(hcl.TraverseAttr); ok {
					localDeps = append(localDeps, step.Name)
				}
			}
		}
		deps[name] = localDeps
	}

	visited := map[string]bool{}
	var ordered []string
	var visit func(string)
	visit = func(name string) {
		if visited[name] {
			return
		}
		visited[name] = true
		for _, dep := range deps[name] {
			if _, exists := attrs[dep]; exists {
				visit(dep)
			}
		}
		ordered = append(ordered, name)
	}
	for _, name := range names {
		visit(name)
	}
	return ordered
}

func safeObject(m map[string]cty.Value) map[string]cty.Value {
	if len(m) == 0 {
		return map[string]cty.Value{"_": cty.StringVal("")}
	}
	return m
}
