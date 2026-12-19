package resolve

// Attached is a value another package keeps for as long as the resolver
// lives, made by create on the first ask for key. It is how a cache about one
// resolver is freed with it: a package-level map keyed by resolver kept every
// resolver ever seen, and all that each held.
func (r *Resolver) Attached(key any, create func() any) any {
	if v, ok := r.attached.Load(key); ok {
		return v
	}

	v, _ := r.attached.LoadOrStore(key, create())

	return v
}
