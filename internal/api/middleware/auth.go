package middleware

import (
	"net/http"
	"strings"

	"github.com/XpertaDK/batter/internal/auth"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// ContextKeyUserID is the key used to store user ID in gin context.
	ContextKeyUserID = "user_id"
	// ContextKeyUsername is the key used to store username in gin context.
	ContextKeyUsername = "username"
	// ContextKeyRole is the key used to store user role in gin context.
	ContextKeyRole = "role"
)

// Auth returns middleware that validates JWT tokens from the Authorization header.
func Auth(jwtManager *auth.JWTManager, db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "authorization header required"})
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authorization format"})
			return
		}

		claims, err := jwtManager.ValidateToken(parts[1])
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			return
		}

		if !setCurrentUser(c, db, claims.UserID) {
			return
		}
		c.Next()
	}
}

// WSAuth validates a JWT token from the ?token= query parameter for WebSocket connections.
func WSAuth(jwtManager *auth.JWTManager, db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.Query("token")
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "token query parameter required"})
			return
		}

		claims, err := jwtManager.ValidateToken(token)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			return
		}

		if !setCurrentUser(c, db, claims.UserID) {
			return
		}
		c.Next()
	}
}

// setCurrentUser loads authorization state from the database instead of
// trusting the role embedded in an access token for its entire lifetime.
// Disabling/deleting an account or changing its role therefore takes effect on
// the next HTTP request or WebSocket handshake.
func setCurrentUser(c *gin.Context, db *pgxpool.Pool, userID string) bool {
	var username, role string
	var active bool
	err := db.QueryRow(c.Request.Context(),
		"SELECT username, role, is_active FROM users WHERE id = $1",
		userID,
	).Scan(&username, &role, &active)
	if err != nil || !active {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "account disabled or unavailable"})
		return false
	}

	c.Set(ContextKeyUserID, userID)
	c.Set(ContextKeyUsername, username)
	c.Set(ContextKeyRole, role)
	return true
}

// RequireRole returns middleware that checks for a minimum role.
// Role hierarchy: admin > operator > viewer
func RequireRole(minRole string) gin.HandlerFunc {
	return func(c *gin.Context) {
		role, exists := c.Get(ContextKeyRole)
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "not authenticated"})
			return
		}

		if !hasMinRole(role.(string), minRole) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "insufficient permissions"})
			return
		}

		c.Next()
	}
}

func hasMinRole(userRole, required string) bool {
	roleLevel := map[string]int{
		"viewer":   0,
		"operator": 1,
		"admin":    2,
	}

	userLevel, ok := roleLevel[userRole]
	if !ok {
		return false
	}
	requiredLevel, ok := roleLevel[required]
	if !ok {
		return false
	}
	return userLevel >= requiredLevel
}
