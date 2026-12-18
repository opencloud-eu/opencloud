package lookup

import "context"

// ForgetSpaceRoot drops the path of a space root from the caches, as after a restart with a cold id cache
func (lu *Lookup) ForgetSpaceRoot(spaceID string) error {
	lu.spaceRootCache.Remove(spaceID)
	return lu.IDCache.Delete(context.Background(), spaceID, spaceID)
}
