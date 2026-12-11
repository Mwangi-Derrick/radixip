package policy

import (
	"strings"
	"time"

	"github.com/Mwangi-Derrick/radixip/lib/go/config"
	"github.com/Mwangi-Derrick/radixip/lib/go/policy/ratelimit"
)

type routeBinding struct {
	path    string
	config  config.RateLimitConfig
	limiter ratelimit.Limiter
}

type RouteTrieNode struct {
	children       map[string]*RouteTrieNode
	methodLimiters map[string]*routeBinding
}

func NewRouteTrie() *RouteTrieNode {
	return &RouteTrieNode{
		children:       make(map[string]*RouteTrieNode),
		methodLimiters: make(map[string]*routeBinding),
	}
}

func (t *RouteTrieNode) AddRoute(path string, method string, rateLimitConfig config.RateLimitConfig) {
	// Validate and normalize inputs
	if path == "" {
		return // Skip invalid routes
	}

	// Remove leading slash for consistent parsing
	if len(path) > 0 && path[0] == '/' {
		path = path[1:]
	}

	// Normalize method to uppercase
	method = strings.ToUpper(method)

	// Parse path segments
	segments := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	currentNode := t

	// Traverse or create nodes for each segment
	for _, segment := range segments {
		if segment == "" {
			continue // Skip empty segments
		}

		// Check if child node exists
		if _, exists := currentNode.children[segment]; !exists {
			// Create new child node
			currentNode.children[segment] = &RouteTrieNode{
				children:       make(map[string]*RouteTrieNode),
				methodLimiters: make(map[string]*routeBinding),
			}
		}

		// Move to child node
		currentNode = currentNode.children[segment]
	}

	// Create token bucket for this specific method
	bucket := ratelimit.NewLimiter(
		rateLimitConfig.Algorithm,
		rateLimitConfig.Capacity,
		rateLimitConfig.RefillRate,
		time.Duration(rateLimitConfig.WindowSeconds)*time.Second,
		rateLimitConfig.TTLSeconds,
		rateLimitConfig.MaxBuckets,
	)
	currentNode.methodLimiters[method] = &routeBinding{strings.Join(segments, "/"), rateLimitConfig, bucket}
}

func (t *RouteTrieNode) Match(path string, method string) ratelimit.Limiter {
	if binding := t.match(path, method); binding != nil {
		return binding.limiter
	}
	return nil
}

// MatchConfig returns the matched rule and its stable route pattern.
func (t *RouteTrieNode) MatchConfig(path string, method string) (string, config.RateLimitConfig, bool) {
	if binding := t.match(path, method); binding != nil {
		return "/" + binding.path, binding.config, true
	}
	return "", config.RateLimitConfig{}, false
}

func (t *RouteTrieNode) match(path string, method string) *routeBinding {
	// Remove leading slash for consistent parsing.
	if len(path) > 0 && path[0] == '/' {
		path = path[1:]
	}

	// Normalize method to uppercase.
	method = strings.ToUpper(method)

	// Parse path segments.
	segments := strings.Split(path, "/")
	currentNode := t
	var lastWildcardNode *RouteTrieNode // best wildcard match seen so far

	for _, segment := range segments {
		if segment == "" {
			continue
		}

		// Check for an exact-segment child first (more specific wins).
		if child, exists := currentNode.children[segment]; exists {
			if wildcard := currentNode.children["*"]; wildcard != nil {
				lastWildcardNode = wildcard
			}
			currentNode = child
		} else if wildcard, exists := currentNode.children["*"]; exists {
			// Wildcard matches any remaining path — record as fallback but keep traversing.
			lastWildcardNode = wildcard
			currentNode = wildcard
		} else {
			// Dead end: fall back to the most-recent wildcard match.
			if lastWildcardNode != nil {
				return lastWildcardNode.lookup(method)
			}
			return nil
		}
	}

	// Prefer the exact terminal node's limiter; fall back to wildcard.
	if lim := currentNode.lookup(method); lim != nil {
		return lim
	}
	if lastWildcardNode != nil {
		return lastWildcardNode.lookup(method)
	}
	return nil
}

func (t *RouteTrieNode) lookup(method string) *routeBinding {
	if binding := t.methodLimiters[method]; binding != nil {
		return binding
	}
	return t.methodLimiters[""]
}

func (t *RouteTrieNode) HasRoute(path string, method string) bool {
	// Remove leading slash for consistent parsing
	if len(path) > 0 && path[0] == '/' {
		path = path[1:]
	}

	// Normalize method to uppercase
	method = strings.ToUpper(method)

	// Parse path segments
	segments := strings.Split(path, "/")
	currentNode := t

	// Traverse the trie
	for _, segment := range segments {
		if segment == "" {
			continue // Skip empty segments
		}

		if node, exists := currentNode.children[segment]; exists {
			currentNode = node
		} else {
			// No matching route found
			return false
		}
	}

	// Return the token bucket for this specific method
	return currentNode.methodLimiters[method] != nil
}

func (t *RouteTrieNode) MatchMethod(method string) ratelimit.Limiter {
	// Normalize method to uppercase
	method = strings.ToUpper(method)

	// Return the token bucket for this specific method
	if binding := t.methodLimiters[method]; binding != nil {
		return binding.limiter
	}
	return nil
}
