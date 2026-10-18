package files

func scopedCreateInput(scope Scope, in CreateInput) CreateInput {
	in.Scope = scope
	return in
}

func scopedUpdateInput(scope Scope, fileID int64, in UpdateInput) UpdateInput {
	in.Scope = scope
	in.FileID = fileID
	return in
}

func scopedDuplicateInput(scope Scope, fileID int64, in DuplicateInput) DuplicateInput {
	in.Scope = scope
	in.FileID = fileID
	return in
}

func scopedSearchInput(scope Scope, in SearchInput) SearchInput {
	in.Scope = scope
	return in
}
