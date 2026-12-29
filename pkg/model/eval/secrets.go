package eval

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

var (
	secretLabelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	secretFieldRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,127}$`)
)

// ValidateSecretName reports whether name is a valid cluster-scoped secret or
// namespace label.
func ValidateSecretName(name string) bool {
	return secretLabelRE.MatchString(name)
}

// ValidateSecretField reports whether field is a valid secret field name.
func ValidateSecretField(field string) bool {
	return secretFieldRE.MatchString(field)
}

// SecretRef is the structured, evaluator-owned identity of a secret field.
// It has no string parser; only evaluator-produced capsule values can become a
// SecretRef.
type SecretRef struct {
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	Instance        string `json:"instance,omitempty"`
	Field           string `json:"field"`
	InstanceIsIndex bool   `json:"instance_is_index,omitempty"`
}

// Format prevents accidental plaintext formatting of sensitive payloads.
func (s SensitiveInput) Format(state fmt.State, verb rune) {
	_, _ = fmt.Fprint(state, "SensitiveInput{[REDACTED]}")
}

// ReferenceName renders the HCL reference syntax used by existing string-map
// config fields. It is not a parser and cannot establish provenance.
func (r SecretRef) ReferenceName() string {
	field := r.referenceField()
	if r.Instance == "" {
		return fmt.Sprintf("secret.%s%s", r.Name, field)
	}
	if r.InstanceIsIndex {
		return fmt.Sprintf("secret.%s[%s]%s", r.Name, r.Instance, field)
	}
	return fmt.Sprintf("secret.%s[%q]%s", r.Name, r.Instance, field)
}

func (r SecretRef) referenceField() string {
	if _, ok := fieldTraversalPath(r.Field); ok {
		return "." + r.Field
	}
	return "[" + strconv.Quote(r.Field) + "]"
}

func fieldTraversalPath(field string) ([]string, bool) {
	parts := strings.Split(field, ".")
	for _, part := range parts {
		if !isTraversalIdentifier(part) {
			return nil, false
		}
	}
	return parts, true
}

func isTraversalIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' {
			continue
		}
		if i > 0 && (c >= '0' && c <= '9' || c == '-') {
			continue
		}
		return false
	}
	return true
}

func splitFieldPath(field string) []string {
	return strings.Split(field, ".")
}

func setSecretField(fields map[string]cty.Value, path []string, value cty.Value) {
	if len(path) == 0 {
		return
	}
	if len(path) == 1 {
		fields[path[0]] = value
		return
	}
	child := map[string]cty.Value{}
	if existing, ok := fields[path[0]]; ok && existing.IsKnown() && !existing.IsNull() && existing.Type().IsObjectType() {
		for key := range existing.Type().AttributeTypes() {
			child[key] = existing.GetAttr(key)
		}
	}
	setSecretField(child, path[1:], value)
	fields[path[0]] = cty.ObjectVal(child)
}

// CanonicalIdentity is intended for deterministic diagnostics/tests only.
func (r SecretRef) CanonicalIdentity() string {
	return r.CanonicalDeclarationIdentity() + "/" + r.Field
}

// CanonicalDeclarationIdentity identifies the declaration/instance without a
// field.
func (r SecretRef) CanonicalDeclarationIdentity() string {
	instance := r.Instance
	if instance == "" {
		instance = "default"
	}
	return fmt.Sprintf("%s/%s/%s", r.Namespace, r.Name, instance)
}

// SensitiveInput is the ephemeral, config-supplied material for one
// declaration/instance. It must never be attached to evaluated output.
type SensitiveInput struct {
	Namespace string            `json:"-"`
	Name      string            `json:"-"`
	Instance  string            `json:"-"`
	Field     string            `json:"-"`
	Fields    []string          `json:"-"`
	String    *string           `json:"-"`
	Map       map[string]string `json:"-"`
}

// Clone returns a deep copy safe for caller ownership.
func (s *SensitiveInput) Clone() *SensitiveInput {
	if s == nil {
		return nil
	}
	out := &SensitiveInput{
		Namespace: s.Namespace,
		Name:      s.Name,
		Instance:  s.Instance,
		Field:     s.Field,
		Fields:    append([]string(nil), s.Fields...),
	}
	if s.String != nil {
		v := *s.String
		out.String = &v
	}
	if s.Map != nil {
		out.Map = make(map[string]string, len(s.Map))
		for k, v := range s.Map {
			out.Map[k] = v
		}
	}
	return out
}

// SecretDeclaration is in-memory declaration metadata. It intentionally
// contains no sensitive value material.
type SecretDeclaration struct {
	Name          string      `json:"name"`
	Namespace     string      `json:"namespace"`
	Fields        []string    `json:"fields"`
	HasValue      bool        `json:"has_value"`
	ValueSupplied bool        `json:"value_supplied"`
	Instance      string      `json:"instance,omitempty"`
	Key           string      `json:"key,omitempty"`
	Ref           SecretRef   `json:"ref"`
	References    []SecretRef `json:"references,omitempty"`
}

// ServiceSecretRefs contains structured references converted at allowed sinks
// for one service.
type ServiceSecretRefs struct {
	Environment map[string]SecretRef `json:"environment,omitempty"`
	BuildArgs   map[string]SecretRef `json:"build_args,omitempty"`
}

// Warning is a non-fatal, source-location-only diagnostic.
type Warning struct {
	Code     string    `json:"code"`
	Message  string    `json:"message"`
	Range    hcl.Range `json:"-"`
	Filename string    `json:"filename,omitempty"`
	Line     int       `json:"line,omitempty"`
	Column   int       `json:"column,omitempty"`
	Scope    string    `json:"scope,omitempty"`
}

// EvalResult is the structured result of one evaluator pass.
type EvalResult struct {
	Context         *hcl.EvalContext           `json:"-"`
	Remain          hcl.Body                   `json:"-"`
	Secrets         []SecretDeclaration        `json:"secrets,omitempty"`
	SensitiveInputs map[string]*SensitiveInput `json:"-"`
	SecretInputs    map[string]*SensitiveInput `json:"-"`
	Warnings        []Warning                  `json:"warnings,omitempty"`

	instances map[string]map[string]*secretInstance
	bindings  map[string]map[string]ServiceSecretRefs
}

// MarshalJSON intentionally excludes contexts, bodies, and sensitive input
// payloads from any incidental JSON serialization.
func (r *EvalResult) MarshalJSON() ([]byte, error) {
	type resultJSON struct {
		Secrets  []SecretDeclaration `json:"secrets,omitempty"`
		Warnings []Warning           `json:"warnings,omitempty"`
	}
	if r == nil {
		return []byte("null"), nil
	}
	return json.Marshal(resultJSON{Secrets: r.Secrets, Warnings: r.Warnings})
}

// SecretDeclarations returns a copy of the declaration metadata.
func (r *EvalResult) SecretDeclarations() []SecretDeclaration {
	if r == nil {
		return nil
	}
	out := make([]SecretDeclaration, len(r.Secrets))
	copy(out, r.Secrets)
	return out
}

// DeclarationsFor returns declaration metadata for a cluster block. The empty
// cluster name is the direct HCluster parse path.
func (r *EvalResult) DeclarationsFor(cluster string) []SecretDeclaration {
	if r == nil {
		return nil
	}
	return declarationsForInstances(r.instances[cluster])
}

// SecretKeyFor returns the canonical sensitive-input key for the direct
// HCluster scope. For cluster-scoped inputs use SecretKeyForCluster.
func (r *EvalResult) SecretKeyFor(namespace, name, instance string) string {
	return secretInputKey("", namespace, name, instance)
}

// SecretKeyForCluster returns the cluster-scoped sensitive-input key.
func (r *EvalResult) SecretKeyForCluster(cluster, namespace, name, instance string) string {
	return secretInputKey(cluster, namespace, name, instance)
}

// BindingsFor returns converted references for a cluster/service.
func (r *EvalResult) BindingsFor(cluster, service string) ServiceSecretRefs {
	if r == nil || r.bindings == nil || r.bindings[cluster] == nil {
		return ServiceSecretRefs{}
	}
	return r.bindings[cluster][service]
}

func secretInputKey(cluster, namespace, name, instance string) string {
	if instance == "" {
		instance = "default"
	}
	if cluster != "" {
		return cluster + "/" + namespace + "/" + name + "/" + instance
	}
	// Direct HCluster parses have no enclosing cluster identity; retain the
	// original namespace/name/instance key for that entry path.
	return namespace + "/" + name + "/" + instance
}

type secretInstance struct {
	ref        SecretRef
	fields     map[string]bool
	hasValue   bool
	instance   string
	key        string
	keyIsIndex bool
	start      int
	value      *SensitiveInput
}

type secretBlock struct {
	Secrets []secretDef `hcl:"secret,block"`
	Remain  hcl.Body    `hcl:",remain"`
}

type secretDef struct {
	Name      string         `hcl:"name,label"`
	DefRange  hcl.Range      `hcl:",def_range"`
	ForEach   *hcl.Attribute `hcl:"for_each,optional"`
	Namespace *hcl.Attribute `hcl:"namespace,optional"`
	Value     *hcl.Attribute `hcl:"value,optional"`
	Field     *hcl.Attribute `hcl:"field,optional"`
	Fields    *hcl.Attribute `hcl:"fields,optional"`
}

type sensitiveVar struct {
	value cty.Value
}

type secretsBuilder struct {
	cluster   string
	ctx       *hcl.EvalContext
	instances map[string]*secretInstance
	inputs    map[string]*SensitiveInput
	sensitive map[string]sensitiveVar
}

func extractSecretDefinitions(body *hclsyntax.Body, ctx *hcl.EvalContext, sensitive map[string]sensitiveVar, cluster ...string) (map[string]*secretInstance, map[string]*SensitiveInput, error) {
	var sb secretBlock
	diags := gohcl.DecodeBody(body, ctx, &sb)
	if diags.HasErrors() {
		return nil, nil, fmt.Errorf("decoding secrets: %s", diags.Error())
	}

	scope := ""
	if len(cluster) > 0 {
		scope = cluster[0]
	}
	builder := &secretsBuilder{
		cluster:   scope,
		ctx:       ctx,
		instances: map[string]*secretInstance{},
		inputs:    map[string]*SensitiveInput{},
		sensitive: sensitive,
	}
	seenDefs := map[string]bool{}
	for _, def := range sb.Secrets {
		if seenDefs[def.Name] {
			return nil, nil, fmt.Errorf("duplicate secret declaration %q", def.Name)
		}
		seenDefs[def.Name] = true
		if !secretLabelRE.MatchString(def.Name) {
			return nil, nil, fmt.Errorf("invalid secret name %q", def.Name)
		}
		if err := builder.expandSecret(def); err != nil {
			return nil, nil, err
		}
	}

	filtered := make([]*hclsyntax.Block, 0, len(body.Blocks))
	for _, block := range body.Blocks {
		if block.Type != "secret" {
			filtered = append(filtered, block)
		}
	}
	body.Blocks = filtered
	return builder.instances, builder.inputs, nil
}

func (b *secretsBuilder) expandSecret(def secretDef) error {
	if def.ForEach == nil {
		return b.resolveSecretInstance(def, &secretInstance{start: def.DefRange.Start.Byte}, def.Name, b.ctx)
	}

	if name, ok := sensitiveVariableUsed(def.ForEach.Expr, b.sensitive); ok {
		return fmt.Errorf("sensitive variable %q may only be used in secret.value", name)
	}
	forEachVal, diags := def.ForEach.Expr.Value(b.ctx)
	if diags.HasErrors() {
		return fmt.Errorf("evaluating for_each in secret %q: %s", def.Name, diags.Error())
	}
	if containsCapsule(forEachVal) {
		return fmt.Errorf("secret %q for_each may not use sensitive values", def.Name)
	}
	keys, values, ok := iterateForEachValue(forEachVal)
	if !ok {
		return fmt.Errorf("unsupported for_each for secret %q", def.Name)
	}
	if len(keys) == 0 {
		return fmt.Errorf("secret %q for_each expansion is empty", def.Name)
	}
	seen := map[string]bool{}
	for i, key := range keys {
		keyStr, keyLabel, keyIsIndex, err := secretForEachKey(key)
		if err != nil {
			return fmt.Errorf("secret %q for_each: %w", def.Name, err)
		}
		if seen[keyStr] {
			return fmt.Errorf("secret %q for_each duplicate key %q", def.Name, keyStr)
		}
		seen[keyStr] = true
		instance := &secretInstance{
			instance:   keyStr,
			key:        keyLabel,
			keyIsIndex: keyIsIndex,
			start:      def.DefRange.Start.Byte,
		}
		iterCtx := b.ctx.NewChild()
		iterCtx.Variables = map[string]cty.Value{
			"var":   b.ctx.Variables["var"],
			"local": b.ctx.Variables["local"],
			"each": cty.ObjectVal(map[string]cty.Value{
				"key":   key,
				"value": values[i],
			}),
		}
		iterCtx.Functions = b.ctx.Functions
		if err := b.resolveSecretInstance(def, instance, def.Name+"-"+keyLabel, iterCtx); err != nil {
			return err
		}
	}
	return nil
}

func (b *secretsBuilder) resolveSecretInstance(def secretDef, instance *secretInstance, logicalName string, ctx *hcl.EvalContext) error {
	if _, exists := b.instances[logicalName]; exists {
		return fmt.Errorf("duplicate secret instance %q", logicalName)
	}
	namespace := "default"
	if def.Namespace != nil {
		if name, ok := sensitiveVariableUsed(def.Namespace.Expr, b.sensitive); ok {
			return fmt.Errorf("sensitive variable %q may only be used in secret.value", name)
		}
		ns, err := staticSecretString(ctx, def.Namespace)
		if err != nil {
			return fmt.Errorf("secret %q namespace: %w", def.Name, err)
		}
		namespace = ns
	}
	if !secretLabelRE.MatchString(namespace) {
		return fmt.Errorf("invalid namespace for secret %q", def.Name)
	}

	field := "value"
	var fields []string
	if def.Field != nil && def.Fields != nil {
		return fmt.Errorf("secret %q cannot set both field and fields", def.Name)
	}
	if def.Field != nil {
		if name, ok := sensitiveVariableUsed(def.Field.Expr, b.sensitive); ok {
			return fmt.Errorf("sensitive variable %q may only be used in secret.value", name)
		}
		f, err := staticSecretString(ctx, def.Field)
		if err != nil {
			return fmt.Errorf("secret %q field: %w", def.Name, err)
		}
		field = f
		if !secretFieldRE.MatchString(field) {
			return fmt.Errorf("invalid field for secret %q", def.Name)
		}
		fields = []string{field}
	}
	if def.Fields != nil {
		if name, ok := sensitiveVariableUsed(def.Fields.Expr, b.sensitive); ok {
			return fmt.Errorf("sensitive variable %q may only be used in secret.value", name)
		}
		fs, err := staticSecretFields(ctx, def.Fields)
		if err != nil {
			return fmt.Errorf("secret %q fields: %w", def.Name, err)
		}
		fields = fs
	}
	if def.Value == nil && def.Fields == nil {
		return fmt.Errorf("secret %q requires fields for reference-only declaration", def.Name)
	}

	instance.ref = SecretRef{
		Namespace:       namespace,
		Name:            def.Name,
		Instance:        instance.instance,
		Field:           field,
		InstanceIsIndex: instance.keyIsIndex,
	}
	instance.fields = map[string]bool{}
	instance.hasValue = def.Value != nil
	instance.key = logicalName

	value, err := b.resolveSecretValue(def, instance, &fields)
	if err != nil {
		return err
	}
	instance.value = value
	for _, f := range fields {
		instance.fields[f] = true
	}
	if len(fields) == 0 {
		return fmt.Errorf("secret %q requires at least one field", def.Name)
	}
	b.instances[logicalName] = instance
	if value != nil {
		b.inputs[secretInputKey(b.cluster, namespace, def.Name, instance.instance)] = value
	}
	return nil
}

func (b *secretsBuilder) resolveSecretValue(def secretDef, instance *secretInstance, fields *[]string) (*SensitiveInput, error) {
	if def.Value == nil {
		return nil, nil
	}
	ref, index, ok := directSensitiveTraversal(def.Value.Expr)
	if !ok {
		return nil, fmt.Errorf("secret %q value must be a direct sensitive variable traversal", def.Name)
	}
	sv, sensitive := b.sensitive[ref.name]
	if !sensitive {
		return nil, fmt.Errorf("secret %q value requires sensitive variable %q", def.Name, ref.name)
	}
	val := sv.value
	if index.eachKey {
		if instance.instance == "" {
			return nil, fmt.Errorf("secret %q value may use each.key only with for_each", def.Name)
		}
		var idx cty.Value
		if instance.keyIsIndex {
			n, _ := strconv.Atoi(instance.instance)
			idx = cty.NumberIntVal(int64(n))
		} else {
			idx = cty.StringVal(instance.instance)
		}
		indexed, err := indexSensitiveValue(val, idx)
		if err != nil {
			return nil, fmt.Errorf("secret %q value index: %w", def.Name, err)
		}
		val = indexed
	} else if index.literal != nil {
		indexed, err := indexSensitiveValue(val, *index.literal)
		if err != nil {
			return nil, fmt.Errorf("secret %q value index: %w", def.Name, err)
		}
		val = indexed
	}
	if !val.IsKnown() {
		return nil, fmt.Errorf("secret %q value is unknown", def.Name)
	}
	if val.IsNull() {
		return nil, fmt.Errorf("secret %q value is null", def.Name)
	}

	input := &SensitiveInput{Namespace: instance.ref.Namespace, Name: instance.ref.Name, Instance: instance.instance}
	switch {
	case val.Type() == cty.String:
		if def.Fields != nil {
			return nil, fmt.Errorf("secret %q string value cannot use fields", def.Name)
		}
		s := val.AsString()
		if s == "" {
			return nil, fmt.Errorf("secret %q value is empty", def.Name)
		}
		selected := instance.ref.Field
		input.Field = selected
		input.Fields = []string{selected}
		input.String = &s
		*fields = []string{selected}
	case val.Type().IsMapType() || val.Type().IsObjectType():
		if def.Field != nil {
			return nil, fmt.Errorf("secret %q map value cannot use field", def.Name)
		}
		if val.LengthInt() == 0 {
			return nil, fmt.Errorf("secret %q value is an empty map", def.Name)
		}
		m := map[string]string{}
		keys := make([]string, 0, val.LengthInt())
		for it := val.ElementIterator(); it.Next(); {
			k, v := it.Element()
			if !k.IsKnown() || k.IsNull() || k.Type() != cty.String {
				return nil, fmt.Errorf("secret %q map keys must be valid field names", def.Name)
			}
			ks := k.AsString()
			if !secretFieldRE.MatchString(ks) {
				return nil, fmt.Errorf("secret %q map keys must be valid field names", def.Name)
			}
			if !v.IsKnown() || v.IsNull() || v.Type() != cty.String {
				return nil, fmt.Errorf("secret %q map values must be non-empty strings", def.Name)
			}
			s := v.AsString()
			if s == "" {
				return nil, fmt.Errorf("secret %q map values must be non-empty strings", def.Name)
			}
			m[ks] = s
			keys = append(keys, ks)
		}
		sort.Strings(keys)
		if def.Fields != nil && !sameStringSet(keys, *fields) {
			return nil, fmt.Errorf("secret %q field set does not match value keys", def.Name)
		}
		input.Fields = append([]string(nil), keys...)
		input.Map = m
		*fields = keys
	default:
		return nil, fmt.Errorf("secret %q value has unsupported type", def.Name)
	}
	return input, nil
}

func declarationsForInstances(instances map[string]*secretInstance) []SecretDeclaration {
	names := make([]string, 0, len(instances))
	for name := range instances {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]SecretDeclaration, 0, len(names))
	for _, name := range names {
		inst := instances[name]
		fields := make([]string, 0, len(inst.fields))
		for f := range inst.fields {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		refs := make([]SecretRef, 0, len(fields))
		for _, f := range fields {
			ref := inst.ref
			ref.Field = f
			refs = append(refs, ref)
		}
		out = append(out, SecretDeclaration{
			Name:          name,
			Namespace:     inst.ref.Namespace,
			Fields:        fields,
			HasValue:      inst.hasValue,
			ValueSupplied: inst.hasValue,
			Instance:      inst.instance,
			Key:           inst.key,
			Ref:           inst.ref,
			References:    refs,
		})
	}
	return out
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

// staticSecretMetadataContext restricts metadata evaluation to literals and the
// current for_each iteration. Sensitive values, ordinary variables, locals, and
// functions are not in scope for declaration identity metadata.
func staticSecretMetadataContext(ctx *hcl.EvalContext) *hcl.EvalContext {
	vars := map[string]cty.Value{}
	if ctx != nil {
		if each, ok := ctx.Variables["each"]; ok {
			vars["each"] = each
		}
	}
	return &hcl.EvalContext{Variables: vars}
}

func staticSecretString(ctx *hcl.EvalContext, attr *hcl.Attribute) (string, error) {
	val, diags := attr.Expr.Value(staticSecretMetadataContext(ctx))
	if diags.HasErrors() || !val.IsKnown() || val.IsNull() || val.Type() != cty.String {
		return "", fmt.Errorf("static string required")
	}
	return val.AsString(), nil
}

func staticSecretFields(ctx *hcl.EvalContext, attr *hcl.Attribute) ([]string, error) {
	val, diags := attr.Expr.Value(staticSecretMetadataContext(ctx))
	if diags.HasErrors() || !val.IsKnown() || val.IsNull() {
		return nil, fmt.Errorf("static list of field names required")
	}
	if !(val.Type().IsListType() || val.Type().IsSetType() || val.Type().IsTupleType()) {
		return nil, fmt.Errorf("static list of field names required")
	}
	seen := map[string]bool{}
	var fields []string
	for it := val.ElementIterator(); it.Next(); {
		_, v := it.Element()
		if !v.IsKnown() || v.IsNull() || v.Type() != cty.String {
			return nil, fmt.Errorf("invalid field name")
		}
		name := v.AsString()
		if !secretFieldRE.MatchString(name) || seen[name] {
			return nil, fmt.Errorf("invalid or duplicate field name")
		}
		seen[name] = true
		fields = append(fields, name)
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("fields must be non-empty")
	}
	sort.Strings(fields)
	return fields, nil
}

func iterateForEachValue(val cty.Value) ([]cty.Value, []cty.Value, bool) {
	if !val.IsKnown() || val.IsNull() {
		return nil, nil, false
	}
	ty := val.Type()
	switch {
	case ty == cty.Number:
		n, acc := val.AsBigFloat().Int64()
		if acc != 0 || n < 0 {
			return nil, nil, false
		}
		keys := make([]cty.Value, 0, n)
		values := make([]cty.Value, 0, n)
		for i := int64(0); i < n; i++ {
			keys = append(keys, cty.NumberIntVal(i))
			values = append(values, cty.NumberIntVal(i))
		}
		return keys, values, true
	case ty.IsListType() || ty.IsTupleType() || ty.IsSetType() || ty.IsMapType() || ty.IsObjectType():
		var keys, values []cty.Value
		for it := val.ElementIterator(); it.Next(); {
			k, v := it.Element()
			keys = append(keys, k)
			values = append(values, v)
		}
		return keys, values, true
	}
	return nil, nil, false
}

func secretForEachKey(key cty.Value) (string, string, bool, error) {
	if !key.IsKnown() || key.IsNull() {
		return "", "", false, fmt.Errorf("invalid instance key")
	}
	if key.Type() == cty.Number {
		n, acc := key.AsBigFloat().Int64()
		if acc != 0 || n < 0 {
			return "", "", false, fmt.Errorf("invalid numeric instance key")
		}
		s := fmt.Sprintf("%d", n)
		return s, s, true, nil
	}
	if key.Type() != cty.String {
		return "", "", false, fmt.Errorf("invalid instance key")
	}
	label := key.AsString()
	if !secretLabelRE.MatchString(label) {
		return "", "", false, fmt.Errorf("invalid map key label")
	}
	return label, label, false, nil
}

type sensitiveValueRef struct {
	name string
}

type sensitiveIndex struct {
	literal *cty.Value
	eachKey bool
}

func directSensitiveTraversal(expr hcl.Expression) (sensitiveValueRef, sensitiveIndex, bool) {
	if _, ok := expr.(*hclsyntax.TemplateWrapExpr); ok {
		return sensitiveValueRef{}, sensitiveIndex{}, false
	}
	traversal, diags := hcl.AbsTraversalForExpr(expr)
	if !diags.HasErrors() {
		name, literal, ok := sensitiveTraversalParts(traversal)
		if !ok {
			return sensitiveValueRef{}, sensitiveIndex{}, false
		}
		return sensitiveValueRef{name: name}, sensitiveIndex{literal: literal}, true
	}
	idx, ok := expr.(*hclsyntax.IndexExpr)
	if !ok {
		return sensitiveValueRef{}, sensitiveIndex{}, false
	}
	coll, diags := hcl.AbsTraversalForExpr(idx.Collection)
	if diags.HasErrors() || len(coll) != 2 {
		return sensitiveValueRef{}, sensitiveIndex{}, false
	}
	name, _, ok := sensitiveTraversalParts(coll)
	if !ok {
		return sensitiveValueRef{}, sensitiveIndex{}, false
	}
	if lit, ok := idx.Key.(*hclsyntax.LiteralValueExpr); ok && lit.Val.IsKnown() && !lit.Val.IsNull() {
		key := lit.Val
		return sensitiveValueRef{name: name}, sensitiveIndex{literal: &key}, true
	}
	keyTraversal, diags := hcl.AbsTraversalForExpr(idx.Key)
	if diags.HasErrors() || len(keyTraversal) != 2 {
		return sensitiveValueRef{}, sensitiveIndex{}, false
	}
	root, rootOK := keyTraversal[0].(hcl.TraverseRoot)
	attr, attrOK := keyTraversal[1].(hcl.TraverseAttr)
	if !rootOK || !attrOK || root.Name != "each" || attr.Name != "key" {
		return sensitiveValueRef{}, sensitiveIndex{}, false
	}
	return sensitiveValueRef{name: name}, sensitiveIndex{eachKey: true}, true
}

func sensitiveTraversalParts(traversal hcl.Traversal) (string, *cty.Value, bool) {
	if len(traversal) < 2 || len(traversal) > 3 {
		return "", nil, false
	}
	root, ok := traversal[0].(hcl.TraverseRoot)
	if !ok || root.Name != "var" {
		return "", nil, false
	}
	attr, ok := traversal[1].(hcl.TraverseAttr)
	if !ok {
		return "", nil, false
	}
	if len(traversal) == 2 {
		return attr.Name, nil, true
	}
	idx, ok := traversal[2].(hcl.TraverseIndex)
	if !ok || !idx.Key.IsKnown() || idx.Key.IsNull() {
		return "", nil, false
	}
	key := idx.Key
	return attr.Name, &key, true
}

func indexSensitiveValue(val cty.Value, index cty.Value) (cty.Value, error) {
	if !val.IsKnown() || val.IsNull() || !index.IsKnown() || index.IsNull() {
		return cty.NilVal, fmt.Errorf("invalid index")
	}
	if !(val.Type().IsListType() || val.Type().IsTupleType() || val.Type().IsSetType() || val.Type().IsMapType() || val.Type().IsObjectType()) {
		return cty.NilVal, fmt.Errorf("invalid index")
	}
	if index.Type() == cty.Number {
		n, acc := index.AsBigFloat().Int64()
		if acc != 0 || n < 0 {
			return cty.NilVal, fmt.Errorf("invalid index")
		}
		switch {
		case val.Type().IsMapType():
			key := cty.StringVal(fmt.Sprintf("%d", n))
			if val.HasIndex(key).True() {
				return val.Index(key), nil
			}
			return cty.NilVal, fmt.Errorf("invalid index")
		case val.Type().IsObjectType():
			key := fmt.Sprintf("%d", n)
			if val.Type().HasAttribute(key) {
				return val.GetAttr(key), nil
			}
			return cty.NilVal, fmt.Errorf("invalid index")
		}
	}
	if val.Type().IsObjectType() {
		if index.Type() != cty.String {
			return cty.NilVal, fmt.Errorf("invalid index")
		}
		key := index.AsString()
		if val.Type().HasAttribute(key) {
			return val.GetAttr(key), nil
		}
		return cty.NilVal, fmt.Errorf("invalid index")
	}
	if val.Type().IsMapType() {
		if index.Type() != cty.String {
			return cty.NilVal, fmt.Errorf("invalid index")
		}
		if val.HasIndex(index).True() {
			return val.Index(index), nil
		}
		return cty.NilVal, fmt.Errorf("invalid index")
	}
	if !val.HasIndex(index).True() {
		return cty.NilVal, fmt.Errorf("invalid index")
	}
	return val.Index(index), nil
}

type secretCapsuleValue struct {
	Ref SecretRef
}

var secretRefCapsuleType = cty.CapsuleWithOps("secret reference", reflect.TypeOf(secretCapsuleValue{}), &cty.CapsuleOps{
	GoString: func(val interface{}) string {
		if ref, ok := secretRefFromCapsule(val); ok {
			return fmt.Sprintf("secret ref %q", ref.ReferenceName())
		}
		return "secret ref"
	},
	TypeGoString: func(reflect.Type) string { return "secretref" },
	RawEquals: func(a, b interface{}) bool {
		ra, aok := secretRefFromCapsule(a)
		rb, bok := secretRefFromCapsule(b)
		return aok && bok && ra == rb
	},
	Equals: func(a, b interface{}) cty.Value {
		ra, aok := secretRefFromCapsule(a)
		rb, bok := secretRefFromCapsule(b)
		if !aok || !bok {
			return cty.False
		}
		return cty.BoolVal(ra == rb)
	},
})

func secretRefFromCapsule(value interface{}) (SecretRef, bool) {
	switch ref := value.(type) {
	case secretCapsuleValue:
		return ref.Ref, true
	case *secretCapsuleValue:
		if ref != nil {
			return ref.Ref, true
		}
	}
	return SecretRef{}, false
}

// SecretRefFromValue converts only evaluator-produced capsule values. Plain
// strings, marker strings, and vault: references never convert.
func SecretRefFromValue(value cty.Value) (SecretRef, error) {
	if !value.IsKnown() || value.IsNull() || value.Type() != secretRefCapsuleType {
		return SecretRef{}, fmt.Errorf("not a secret reference")
	}
	ref, ok := secretRefFromCapsule(value.EncapsulatedValue())
	if !ok {
		return SecretRef{}, fmt.Errorf("not a secret reference")
	}
	return ref, nil
}

// ResolveSecretRef validates a reference against declaration metadata and
// returns the canonical declaration namespace.
func ResolveSecretRef(ref SecretRef, declarations []SecretDeclaration) (SecretRef, error) {
	for _, decl := range declarations {
		if decl.Ref.Name != ref.Name || decl.Instance != ref.Instance {
			continue
		}
		for _, field := range decl.Fields {
			if field == ref.Field {
				ref.Namespace = decl.Namespace
				return ref, nil
			}
		}
		return SecretRef{}, fmt.Errorf("unknown field %q for secret %q", ref.Field, ref.Name)
	}
	return SecretRef{}, fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
}

func containsCapsule(value cty.Value) bool {
	if !value.IsKnown() || value.IsNull() {
		return false
	}
	if value.Type() == secretRefCapsuleType {
		return true
	}
	if !value.CanIterateElements() {
		return false
	}
	for it := value.ElementIterator(); it.Next(); {
		_, v := it.Element()
		if containsCapsule(v) {
			return true
		}
	}
	return false
}

func sensitiveVariableUsed(expr hcl.Expression, sensitive map[string]sensitiveVar) (string, bool) {
	for _, traversal := range expr.Variables() {
		if name, ok := sensitiveTraversalName(traversal, sensitive); ok {
			return name, true
		}
	}
	return "", false
}

// sensitiveTraversalName recognizes direct attribute access, dynamic index
// access, and whole-var references. Sensitive values are absent from the
// general var namespace, so any whole-var expression is rejected whenever a
// sensitive variable exists instead of being allowed to return an empty value.
func sensitiveTraversalName(traversal hcl.Traversal, sensitive map[string]sensitiveVar) (string, bool) {
	if traversal.RootName() != "var" {
		return "", false
	}
	if len(traversal) == 1 {
		for name := range sensitive {
			return name, true
		}
		return "", false
	}
	switch step := traversal[1].(type) {
	case hcl.TraverseAttr:
		if _, isSensitive := sensitive[step.Name]; isSensitive {
			return step.Name, true
		}
	case hcl.TraverseIndex:
		if step.Key.IsKnown() && !step.Key.IsNull() && step.Key.Type() == cty.String {
			name := step.Key.AsString()
			if _, isSensitive := sensitive[name]; isSensitive {
				return name, true
			}
		}
	}
	return "", false
}

// validateSensitiveUses rejects sensitive variables used outside secret.value.
func validateSensitiveUses(body hcl.Body, sensitive map[string]sensitiveVar) error {
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	return validateSensitiveBody(syntaxBody, sensitive, false)
}

func validateSensitiveBody(body *hclsyntax.Body, sensitive map[string]sensitiveVar, insideSecret bool) error {
	for name, attr := range body.Attributes {
		if insideSecret && name == "value" {
			continue
		}
		for _, traversal := range attr.Expr.Variables() {
			if name, isSensitive := sensitiveTraversalName(traversal, sensitive); isSensitive {
				return fmt.Errorf("sensitive variable %q may only be used in secret.value", name)
			}
		}
	}
	for _, block := range body.Blocks {
		if err := validateSensitiveBody(block.Body, sensitive, block.Type == "secret"); err != nil {
			return err
		}
	}
	return nil
}

// extractSecretsFromClusterBodies extracts top-level declarations (the
// HCluster entry path) and declarations nested in cluster blocks (the
// HManifest entry path). Secret blocks are removed from the body afterwards.
func extractSecretsFromClusterBodies(body hcl.Body, ctx *hcl.EvalContext, sensitive map[string]sensitiveVar) (map[string]map[string]*secretInstance, map[string]*SensitiveInput, error) {
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return nil, nil, nil
	}
	instances := map[string]map[string]*secretInstance{}
	inputs := map[string]*SensitiveInput{}

	hasCluster := false
	for _, block := range syntaxBody.Blocks {
		if block.Type == "cluster" {
			hasCluster = true
			break
		}
	}
	topInstances, topInputs, err := extractSecretDefinitions(syntaxBody, ctx, sensitive)
	if err != nil {
		return nil, nil, err
	}
	if hasCluster && len(topInstances) > 0 {
		return nil, nil, fmt.Errorf("secret blocks must be declared inside a cluster block")
	}
	instances[""] = topInstances
	for k, v := range topInputs {
		inputs[k] = v
	}

	for _, block := range syntaxBody.Blocks {
		if block.Type != "cluster" {
			continue
		}
		name := ""
		if len(block.Labels) > 0 {
			name = block.Labels[0]
		}
		clusterInstances, clusterInputs, err := extractSecretDefinitions(block.Body, ctx, sensitive, name)
		if err != nil {
			return nil, nil, err
		}
		if _, exists := instances[name]; exists && name != "" {
			return nil, nil, fmt.Errorf("duplicate cluster %q", name)
		}
		instances[name] = clusterInstances
		for k, v := range clusterInputs {
			inputs[k] = v
		}
	}
	return instances, inputs, nil
}

func sortedClusterNames(instances map[string]map[string]*secretInstance) []string {
	names := make([]string, 0, len(instances))
	for name := range instances {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedSecretNames(instances map[string]*secretInstance) []string {
	names := make([]string, 0, len(instances))
	for name := range instances {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func buildSecretNamespace(instances map[string]map[string]*secretInstance, stringsOnly bool) cty.Value {
	root := map[string]cty.Value{}
	for _, cluster := range sortedClusterNames(instances) {
		for _, logical := range sortedSecretNames(instances[cluster]) {
			mergeSecretInstance(root, instances[cluster][logical], stringsOnly)
		}
	}
	return cty.ObjectVal(safeObject(root))
}

func mergeSecretInstance(root map[string]cty.Value, inst *secretInstance, stringsOnly bool) {
	block := inst.ref.Name
	fieldNames := make([]string, 0, len(inst.fields))
	for f := range inst.fields {
		fieldNames = append(fieldNames, f)
	}
	sort.Strings(fieldNames)

	fieldValues := make(map[string]cty.Value, len(fieldNames))
	for _, f := range fieldNames {
		ref := inst.ref
		ref.Field = f
		if stringsOnly {
			fieldValues[f] = cty.StringVal(ref.ReferenceName())
		} else {
			fieldValues[f] = cty.CapsuleVal(secretRefCapsuleType, &secretCapsuleValue{Ref: ref})
		}
	}

	// Expose literal field keys for bracket access and traversal aliases for
	// dotted field names. Exact field names take precedence over aliases so a
	// declaration containing both "db" and "db.password" remains usable.
	fields := map[string]cty.Value{}
	for _, f := range fieldNames {
		fields[f] = fieldValues[f]
	}
	for _, f := range fieldNames {
		path, ok := fieldTraversalPath(f)
		if !ok || len(path) < 2 {
			continue
		}
		if _, exact := fields[path[0]]; exact {
			continue
		}
		setSecretField(fields, path, fieldValues[f])
	}
	value := cty.ObjectVal(fields)
	if inst.instance == "" {
		root[block] = value
		return
	}
	if inst.keyIsIndex {
		indices := map[int]cty.Value{}
		max := -1
		if existing := root[block]; existing != cty.NilVal && existing.IsKnown() && !existing.IsNull() && existing.Type().IsTupleType() {
			i := 0
			for it := existing.ElementIterator(); it.Next(); {
				_, v := it.Element()
				indices[i] = v
				if i > max {
					max = i
				}
				i++
			}
		}
		n, _ := strconv.Atoi(inst.instance)
		indices[n] = value
		if n > max {
			max = n
		}
		values := make([]cty.Value, 0, max+1)
		for i := 0; i <= max; i++ {
			if value, ok := indices[i]; ok {
				values = append(values, value)
			} else {
				values = append(values, cty.EmptyObjectVal)
			}
		}
		root[block] = cty.TupleVal(values)
		return
	}
	existing := map[string]cty.Value{}
	if current := root[block]; current != cty.NilVal && current.IsKnown() && !current.IsNull() {
		switch {
		case current.Type().IsMapType():
			for k, v := range current.AsValueMap() {
				existing[k] = v
			}
		case current.Type().IsObjectType():
			for k := range current.Type().AttributeTypes() {
				existing[k] = current.GetAttr(k)
			}
		}
	}
	existing[inst.instance] = value
	// Object attributes may have different concrete types, so an object (not
	// a homogeneous cty.Map) is required when instances select different
	// fields, e.g. one instance yields {token=...} and another {password=...}.
	root[block] = cty.ObjectVal(existing)
}

// ConfigContext returns a context for model decoding with all declarations
// exposed as reference-shaped strings. Only the model's validated bindings
// establish provenance for these strings.
func (r *EvalResult) ConfigContext() *hcl.EvalContext {
	return r.ConfigContextFor("")
}

// ConfigContextFor returns a model-decoding context scoped to one cluster.
// The empty cluster name addresses top-level HCluster declarations.
func (r *EvalResult) ConfigContextFor(cluster string) *hcl.EvalContext {
	return r.contextForScope(cluster, true)
}

// ConfigContextAll returns the full merged namespace for compatibility. Model
// decoding should use ConfigContextFor or ConfigContextAll per cluster.
func (r *EvalResult) ConfigContextAll() *hcl.EvalContext {
	if r == nil || r.Context == nil {
		return nil
	}
	vars := make(map[string]cty.Value, len(r.Context.Variables))
	for k, v := range r.Context.Variables {
		vars[k] = v
	}
	vars["secret"] = buildSecretNamespace(r.instances, true)
	return &hcl.EvalContext{Variables: vars, Functions: r.Context.Functions}
}

func (r *EvalResult) contextForScope(cluster string, stringsOnly bool) *hcl.EvalContext {
	if r == nil || r.Context == nil {
		return nil
	}
	vars := make(map[string]cty.Value, len(r.Context.Variables))
	for k, v := range r.Context.Variables {
		vars[k] = v
	}
	scoped := map[string]map[string]*secretInstance{}
	if instances, ok := r.instances[cluster]; ok {
		scoped[cluster] = instances
	}
	vars["secret"] = buildSecretNamespace(scoped, stringsOnly)
	return &hcl.EvalContext{Variables: vars, Functions: r.Context.Functions}
}

// WarningsFor returns source-located warnings for one cluster scope.
func (r *EvalResult) WarningsFor(scope string) []Warning {
	if r == nil {
		return nil
	}
	var out []Warning
	for _, warning := range r.Warnings {
		if warning.Scope == scope {
			out = append(out, warning)
		}
	}
	return out
}

// PrepareConfigBody rewrites expressions that evaluated to capsule-bearing
// values into equivalent strings for the existing string-map config schema.
// It is called only after BindSecretReferences has validated sink provenance.
func (r *EvalResult) PrepareConfigBody() {
	r.PrepareBodyForScope(r.Remain, "")
}

// PrepareBodyForScope rewrites expressions that evaluated to capsule-bearing
// values using only declarations from the given cluster scope.
func (r *EvalResult) PrepareBodyForScope(body hcl.Body, scope string) {
	if r == nil || r.Context == nil {
		return
	}
	if syntaxBody, ok := body.(*hclsyntax.Body); ok {
		ctx := r.contextForScope(scope, false)
		r.prepareBody(syntaxBody, ctx)
	}
}

func (r *EvalResult) prepareBody(body *hclsyntax.Body, ctx *hcl.EvalContext) {
	for name, attr := range body.Attributes {
		if value, ok := r.materialize(attr.Expr, ctx); ok {
			body.Attributes[name] = &hclsyntax.Attribute{
				Name:        attr.Name,
				Expr:        &hclsyntax.LiteralValueExpr{Val: value, SrcRange: attr.Expr.Range()},
				SrcRange:    attr.SrcRange,
				NameRange:   attr.NameRange,
				EqualsRange: attr.EqualsRange,
			}
		}
	}
	for _, block := range body.Blocks {
		if block.Body != nil {
			r.prepareBody(block.Body, ctx)
		}
	}
}

func (r *EvalResult) materialize(expr hcl.Expression, ctx *hcl.EvalContext) (cty.Value, bool) {
	value, diags := expr.Value(ctx)
	if diags.HasErrors() || !value.IsKnown() || value.IsNull() || !containsCapsule(value) {
		return cty.NilVal, false
	}
	return materializeCapsuleValue(value), true
}

func materializeCapsuleValue(value cty.Value) cty.Value {
	if ref, err := SecretRefFromValue(value); err == nil {
		return cty.StringVal(ref.ReferenceName())
	}
	if !value.CanIterateElements() {
		return value
	}
	if value.Type().IsMapType() || value.Type().IsObjectType() {
		out := map[string]cty.Value{}
		for it := value.ElementIterator(); it.Next(); {
			k, v := it.Element()
			out[k.AsString()] = materializeCapsuleValue(v)
		}
		if value.Type().IsObjectType() {
			return cty.ObjectVal(out)
		}
		return cty.MapVal(out)
	}
	values := []cty.Value{}
	for it := value.ElementIterator(); it.Next(); {
		_, v := it.Element()
		values = append(values, materializeCapsuleValue(v))
	}
	if value.Type().IsSetType() {
		return cty.SetVal(values)
	}
	return cty.TupleVal(values)
}

func referenceFromTraversal(traversal hcl.Traversal) (SecretRef, error) {
	if len(traversal) < 3 {
		return SecretRef{}, fmt.Errorf("invalid secret reference shape")
	}
	root, ok := traversal[0].(hcl.TraverseRoot)
	if !ok || root.Name != "secret" {
		return SecretRef{}, fmt.Errorf("invalid secret reference shape")
	}
	nameStep, ok := traversal[1].(hcl.TraverseAttr)
	if !ok {
		return SecretRef{}, fmt.Errorf("invalid secret reference shape")
	}
	ref := SecretRef{Namespace: "default", Name: nameStep.Name}

	fieldStep := 2
	if index, ok := traversal[2].(hcl.TraverseIndex); ok {
		if !index.Key.IsKnown() || index.Key.IsNull() {
			return SecretRef{}, fmt.Errorf("invalid secret reference shape")
		}
		// A single bracket step after the name can be a default-instance
		// field (secret.db["password"]); with a following field step it is an
		// instance key (secret.db["tenant"].password).
		if len(traversal) == 3 {
			if index.Key.Type() != cty.String {
				return SecretRef{}, fmt.Errorf("invalid secret reference shape")
			}
			ref.Field = index.Key.AsString()
			return ref, nil
		}
		switch index.Key.Type() {
		case cty.String:
			ref.Instance = index.Key.AsString()
		case cty.Number:
			n, acc := index.Key.AsBigFloat().Int64()
			if acc != 0 {
				return SecretRef{}, fmt.Errorf("invalid secret reference shape")
			}
			ref.Instance = fmt.Sprintf("%d", n)
			ref.InstanceIsIndex = true
		default:
			return SecretRef{}, fmt.Errorf("invalid secret reference shape")
		}
		fieldStep = 3
	}

	var field string
	for _, rawStep := range traversal[fieldStep:] {
		switch step := rawStep.(type) {
		case hcl.TraverseAttr:
			if field != "" {
				field += "."
			}
			field += step.Name
		case hcl.TraverseIndex:
			if !step.Key.IsKnown() || step.Key.IsNull() || step.Key.Type() != cty.String {
				return SecretRef{}, fmt.Errorf("invalid secret reference shape")
			}
			if field != "" {
				field += "."
			}
			field += step.Key.AsString()
		default:
			return SecretRef{}, fmt.Errorf("invalid secret reference shape")
		}
	}
	if field == "" {
		return SecretRef{}, fmt.Errorf("invalid secret reference shape")
	}
	ref.Field = field
	return ref, nil
}

func lookupSecretInstance(instances map[string]*secretInstance, ref SecretRef) *secretInstance {
	for _, inst := range instances {
		if inst.ref.Name == ref.Name && inst.instance == ref.Instance && inst.keyIsIndex == ref.InstanceIsIndex {
			return inst
		}
	}
	return nil
}

// BindSecretReferences validates every secret reference in model sink position
// and records the structured conversion. It must run before PrepareConfigBody.
func (r *EvalResult) BindSecretReferences(body hcl.Body) error {
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	if r.bindings == nil {
		r.bindings = map[string]map[string]ServiceSecretRefs{}
	}
	return r.bindBody(syntaxBody, "")
}

func (r *EvalResult) bindBody(body *hclsyntax.Body, scope string) error {
	for _, attr := range body.Attributes {
		if err := rejectSecretTraversal(attr.Expr); err != nil {
			return err
		}
	}
	for _, block := range body.Blocks {
		switch block.Type {
		case "cluster":
			cluster := scope
			if len(block.Labels) > 0 {
				cluster = block.Labels[0]
			}
			if err := r.bindBody(block.Body, cluster); err != nil {
				return err
			}
		case "service":
			name := ""
			if len(block.Labels) > 0 {
				name = block.Labels[0]
			}
			refs := ServiceSecretRefs{}
			for attrName, attr := range block.Body.Attributes {
				switch attrName {
				case "environment":
					env, err := r.collectSinkRefs(attr.Expr, r.contextForScope(scope, false), scope, "environment")
					if err != nil {
						return fmt.Errorf("service %q: %w", name, err)
					}
					refs.Environment = env
				default:
					if err := rejectSecretTraversal(attr.Expr); err != nil {
						return fmt.Errorf("service %q %s: %w", name, attrName, err)
					}
				}
			}
			for _, child := range block.Body.Blocks {
				switch child.Type {
				case "build":
					for attrName, attr := range child.Body.Attributes {
						if attrName == "args" {
							args, err := r.collectSinkRefs(attr.Expr, r.contextForScope(scope, false), scope, "build args")
							if err != nil {
								return fmt.Errorf("service %q: %w", name, err)
							}
							refs.BuildArgs = args
							continue
						}
						if err := rejectSecretTraversal(attr.Expr); err != nil {
							return fmt.Errorf("service %q build %s: %w", name, attrName, err)
						}
					}
				default:
					for _, attr := range child.Body.Attributes {
						if err := rejectSecretTraversal(attr.Expr); err != nil {
							return fmt.Errorf("service %q %s: %w", name, child.Type, err)
						}
					}
				}
			}
			if len(refs.Environment) > 0 || len(refs.BuildArgs) > 0 {
				if r.bindings[scope] == nil {
					r.bindings[scope] = map[string]ServiceSecretRefs{}
				}
				r.bindings[scope][name] = refs
			}
		default:
			for _, attr := range block.Body.Attributes {
				if err := rejectSecretTraversal(attr.Expr); err != nil {
					return fmt.Errorf("%s: %w", block.Type, err)
				}
			}
		}
	}
	return nil
}

func (r *EvalResult) collectSinkRefs(expr hcl.Expression, ctx *hcl.EvalContext, scope, kind string) (map[string]SecretRef, error) {
	value, diags := expr.Value(ctx)
	if diags.HasErrors() {
		return nil, fmt.Errorf("evaluating %s: %s", kind, diags.Error())
	}
	if !value.IsKnown() || value.IsNull() || !(value.Type().IsMapType() || value.Type().IsObjectType()) {
		if containsCapsule(value) {
			return nil, fmt.Errorf("secret references in %s must be direct string map values", kind)
		}
		return nil, nil
	}
	refs := map[string]SecretRef{}
	for it := value.ElementIterator(); it.Next(); {
		key, item := it.Element()
		ref, err := SecretRefFromValue(item)
		if err == nil {
			inst := lookupSecretInstance(r.instances[scope], ref)
			if inst == nil || !inst.fields[ref.Field] {
				return nil, fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
			}
			refs[key.AsString()] = ref
			continue
		}
		if containsCapsule(item) {
			return nil, fmt.Errorf("secret references in %s must be direct string values", kind)
		}
	}
	return refs, nil
}

func rejectSecretTraversal(expr hcl.Expression) error {
	for _, traversal := range expr.Variables() {
		if traversal.RootName() == "cluster" {
			for _, step := range traversal[1:] {
				if attr, ok := step.(hcl.TraverseAttr); ok && attr.Name == "secret" {
					return fmt.Errorf("cross-cluster secret references are not allowed")
				}
			}
		}
		if traversal.RootName() == "secret" {
			return fmt.Errorf("secret references are not allowed here")
		}
	}
	return nil
}

// ValidateSecretReferences enforces references exist in their cluster scope
// and are not forward references from the declaration's own source position.
func (r *EvalResult) ValidateSecretReferences(body hcl.Body) error {
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	return r.validateReferenceBody(syntaxBody, "", false)
}

// ValidateStaticSecretReferences validates references whose traversal can be
// resolved without evaluating dynamic each.* expressions. Dynamic indices are
// checked after expansion, once they have become literal keys.
func (r *EvalResult) ValidateStaticSecretReferences(body hcl.Body) error {
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	return r.validateReferenceBody(syntaxBody, "", true)
}

func (r *EvalResult) validateReferenceBody(body *hclsyntax.Body, scope string, skipDynamic bool) error {
	for _, attr := range body.Attributes {
		if err := r.validateReferenceExpression(attr.Expr, scope, skipDynamic); err != nil {
			return err
		}
	}
	for _, block := range body.Blocks {
		nextScope := scope
		if block.Type == "cluster" && len(block.Labels) > 0 {
			nextScope = block.Labels[0]
		}
		if err := r.validateReferenceBody(block.Body, nextScope, skipDynamic); err != nil {
			return err
		}
	}
	return nil
}

func (r *EvalResult) validateReferenceExpression(expr hcl.Expression, scope string, skipDynamic bool) error {
	for _, traversal := range expr.Variables() {
		if traversal.RootName() == "cluster" {
			for _, step := range traversal[1:] {
				if attr, ok := step.(hcl.TraverseAttr); ok && attr.Name == "secret" {
					return fmt.Errorf("cross-cluster secret references are not allowed")
				}
			}
		}
		if traversal.RootName() != "secret" {
			continue
		}
		if skipDynamic {
			if name, ok := staticSecretTraversalName(traversal); ok {
				if err := r.validateStaticSecretPrefix(name, scope, expr.Range()); err != nil {
					return err
				}
				continue
			}
		}
		ref, err := referenceFromTraversal(traversal)
		if err != nil {
			return err
		}
		inst := lookupSecretInstance(r.instances[scope], ref)
		if inst == nil {
			return fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
		}
		if !inst.fields[ref.Field] {
			return fmt.Errorf("unknown field %q for secret %q", ref.Field, ref.Name)
		}
		if expr.Range().Start.Byte < inst.start {
			return fmt.Errorf("forward secret reference %q", ref.ReferenceName())
		}
	}
	return nil
}

func staticSecretTraversalName(traversal hcl.Traversal) (string, bool) {
	if len(traversal) < 2 {
		return "", false
	}
	nameStep, ok := traversal[1].(hcl.TraverseAttr)
	if !ok {
		return "", false
	}
	if len(traversal) >= 3 {
		index, ok := traversal[2].(hcl.TraverseIndex)
		if !ok || (index.Key.IsKnown() && !index.Key.IsNull()) {
			return "", false
		}
	}
	return nameStep.Name, true
}

func (r *EvalResult) validateStaticSecretPrefix(name, scope string, rng hcl.Range) error {
	found := false
	for _, inst := range r.instances[scope] {
		if inst.ref.Name != name {
			continue
		}
		found = true
		if rng.Start.Byte < inst.start {
			return fmt.Errorf("forward secret reference %q", inst.ref.ReferenceName())
		}
	}
	if !found {
		return fmt.Errorf("unknown secret reference %q", "secret."+name)
	}
	return nil
}

func traversalHasDynamicIndex(traversal hcl.Traversal) bool {
	for _, step := range traversal {
		index, ok := step.(hcl.TraverseIndex)
		if !ok {
			continue
		}
		if !index.Key.IsKnown() || index.Key.IsNull() {
			return true
		}
	}
	return false
}

type inlineVaultRef struct {
	Path  string
	Field string
	Range hcl.Range
}

func collectInlineVaultRefs(body hcl.Body) map[string][]inlineVaultRef {
	result := map[string][]inlineVaultRef{}
	syntaxBody, ok := body.(*hclsyntax.Body)
	if !ok {
		return result
	}
	walkInlineRefs(syntaxBody, "", result)
	return result
}

func walkInlineRefs(body *hclsyntax.Body, scope string, result map[string][]inlineVaultRef) {
	for _, attr := range body.Attributes {
		for _, literal := range literalStrings(attr.Expr) {
			if !secret.IsVaultReference(literal) {
				continue
			}
			ref, _ := secret.ParseVaultReference(literal)
			result[scope] = append(result[scope], inlineVaultRef{
				Path:  normalizeVaultPath(ref.Path),
				Field: ref.Field,
				Range: attr.Expr.Range(),
			})
		}
	}
	for _, block := range body.Blocks {
		nextScope := scope
		if block.Type == "cluster" && len(block.Labels) > 0 {
			nextScope = block.Labels[0]
		}
		walkInlineRefs(block.Body, nextScope, result)
	}
}

func literalStrings(expr hcl.Expression) []string {
	var values []string
	node, ok := expr.(hclsyntax.Node)
	if !ok {
		return values
	}
	hclsyntax.VisitAll(node, func(node hclsyntax.Node) hcl.Diagnostics {
		lit, ok := node.(*hclsyntax.LiteralValueExpr)
		if !ok || !lit.Val.IsKnown() || lit.Val.IsNull() || lit.Val.Type() != cty.String {
			return nil
		}
		values = append(values, lit.Val.AsString())
		return nil
	})
	return values
}

func normalizeVaultPath(path string) string {
	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	out := parts[:0]
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, "/")
}

func collectLegacySecretWarnings(body hcl.Body) []Warning {
	inline := collectInlineVaultRefs(body)
	var warnings []Warning
	for _, scope := range sortedInlineScopes(inline) {
		for _, ref := range inline[scope] {
			warnings = append(warnings, Warning{
				Code:     "legacy_secret_reference",
				Message:  "inline vault: reference is deprecated; use a secret block",
				Range:    ref.Range,
				Filename: ref.Range.Filename,
				Line:     ref.Range.Start.Line,
				Column:   ref.Range.Start.Column,
				Scope:    scope,
			})
		}
	}
	return warnings
}

func sortedInlineScopes(inline map[string][]inlineVaultRef) []string {
	names := make([]string, 0, len(inline))
	for name := range inline {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// InlineReference is a source-located inline vault reference. It never
// carries the original literal.
type InlineReference struct {
	Path  string
	Field string
	Range hcl.Range
}

// InlineReferences returns normalized inline vault references for a cluster.
func (r *EvalResult) InlineReferences(cluster string) []InlineReference {
	if r == nil {
		return nil
	}
	inline := collectInlineVaultRefs(r.Remain)
	refs := inline[cluster]
	out := make([]InlineReference, 0, len(refs))
	for _, ref := range refs {
		out = append(out, InlineReference{Path: ref.Path, Field: ref.Field, Range: ref.Range})
	}
	return out
}
