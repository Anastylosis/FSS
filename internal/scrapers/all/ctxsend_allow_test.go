package all

// unguardedSendAllowed lists, per file:function, the SceneResult sends that
// are not in a select on ctx.Done(), with how many and why. An entry whose
// count no longer matches, or whose sends are gone, fails the test.
var unguardedSendAllowed = map[string]allowedSends{}

type allowedSends struct {
	n   int
	why string
}
