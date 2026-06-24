package eval

import "github.com/rohanthewiz/go-styl/internal/value"

// Scope is a lexical scope in the variable chain. Lookups walk outward to the
// parent; assignments bind in the current scope.
type Scope struct {
	vars   map[string]value.Value
	parent *Scope
}

// NewScope creates a root scope.
func NewScope() *Scope {
	return &Scope{vars: map[string]value.Value{}}
}

// Child creates a nested scope.
func (s *Scope) Child() *Scope {
	return &Scope{vars: map[string]value.Value{}, parent: s}
}

// Get resolves a variable by walking outward through enclosing scopes.
func (s *Scope) Get(name string) (value.Value, bool) {
	for sc := s; sc != nil; sc = sc.parent {
		if v, ok := sc.vars[name]; ok {
			return v, true
		}
	}
	return nil, false
}

// Set binds name in the current scope.
func (s *Scope) Set(name string, v value.Value) {
	s.vars[name] = v
}

// Has reports whether name is defined anywhere in the chain.
func (s *Scope) Has(name string) bool {
	_, ok := s.Get(name)
	return ok
}
