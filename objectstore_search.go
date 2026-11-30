package mwanachamagit

type TextHit struct {
	Segment int
	SHA     string
	Score   float64
	Snippet string
}

func (s *ObjectStore) SearchText(match string, limit int) ([]TextHit, error) {
	return nil, nil
}
