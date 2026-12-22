package api

import (
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

type userJSON struct {
	ID   int64      `json:"id"`
	Name string     `json:"name"`
	Role store.Role `json:"role"`
}

func toUser(u store.User) userJSON { return userJSON{u.ID, u.Name, u.Role} }

func (s *Server) setupState(w http.ResponseWriter, r *http.Request) error {
	needed, err := s.Auth.NeedsSetup(r.Context())
	if err != nil {
		return err
	}
	guests, err := s.Store.GuestAccess(r.Context())
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string]bool{"needed": needed, "guests": guests})
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Name, Password string }
	r.Body = http.MaxBytesReader(w, r.Body, maxLogin)
	if err := receive(w, r, &in); err != nil {
		return err
	}
	u, err := s.Auth.Setup(r.Context(), in.Name, in.Password)
	if err != nil {
		return err
	}
	s.Log.Info("first account created", "name", u.Name, "from", clientAddr(r))
	token, err := s.Auth.StartSession(r.Context(), u)
	if err != nil {
		return err
	}
	setCookie(w, r, token, auth.SessionLength)
	return send(w, http.StatusCreated, toUser(u))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Name, Password string }
	r.Body = http.MaxBytesReader(w, r.Body, maxLogin)
	if err := receive(w, r, &in); err != nil {
		return err
	}
	token, u, err := s.Auth.Login(r.Context(), clientAddr(r), in.Name, in.Password)
	if err != nil {
		s.Log.Warn("login failed", "from", clientAddr(r), "error", err)
		return err
	}
	setCookie(w, r, token, auth.SessionLength)
	return send(w, http.StatusOK, toUser(u))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	if err := s.Auth.Logout(r.Context(), session); err != nil {
		return err
	}
	setCookie(w, r, "", 0)
	return done(w)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	return send(w, http.StatusOK, toUser(session.User))
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	var in struct{ Current, Password string }
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if err := s.Auth.ChangePassword(r.Context(), clientAddr(r), session, in.Current, in.Password); err != nil {
		return err
	}
	return done(w)
}

func (s *Server) users(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	users, err := s.Store.Users(r.Context())
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string][]userJSON{"users": convert(users, toUser)})
}

func (s *Server) addUser(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	var in struct {
		Name, Password string
		Role           store.Role
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	u, err := s.Auth.AddUser(r.Context(), in.Name, in.Password, in.Role)
	if err != nil {
		return err
	}
	return send(w, http.StatusCreated, toUser(u))
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Password string
		Role     store.Role
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if id == session.User.ID && in.Password != "" {
		return invalid("To change your own password, give the current one too, at /api/v1/me/password.")
	}
	if err := s.Auth.UpdateUser(r.Context(), id, in.Role, in.Password); err != nil {
		return err
	}
	if in.Password != "" && s.Music != nil {
		s.Music.DisconnectUser(id)
		s.PublishApps(id)
	}
	return done(w)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteUser(r.Context(), id); err != nil {
		return err
	}
	if s.Music != nil {
		s.Music.DisconnectUser(id)
	}
	return done(w)
}

// convert applies f to each element. The result is never nil, so that it
// becomes [] in JSON and not null.
func convert[A, B any](from []A, f func(A) B) []B {
	to := make([]B, 0, len(from))
	for _, a := range from {
		to = append(to, f(a))
	}
	return to
}
