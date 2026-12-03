package cart

// Links counts hard Links of a cart; see [Links] for details.
// Links on a later line stays as prose.
var Links = 0

// The number of Notes in a cart; see [Links].
var Notes = Links + 1

//go:generate echo Tags
/* Tags marks Tags of a cart. */
var Tags = 0

// Kindness is a word starting with Kind.
var Kind = 0
