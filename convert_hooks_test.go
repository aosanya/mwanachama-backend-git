package mwanachamagit

func failAfterObjects(err error) ConvertOption {
	return func(c *converter) {
		c.afterObjects = func() error { return err }
	}
}
