package writing

// CloneConversation returns an independent snapshot suitable for encoding after unlocking.
func CloneConversation(c Conversation) Conversation {
	c.Messages = append([]Message(nil), c.Messages...)
	if c.Memory != nil {
		m := *c.Memory
		c.Memory = &m
	}
	return c
}

// CloneRun copies all mutable fields without changing source selection flags.
func CloneRun(r Run) Run {
	if r.DocumentChange != nil {
		change := *r.DocumentChange
		r.DocumentChange = &change
	}
	r.OutlineHistory = append([]OutlineHistoryEntry(nil), r.OutlineHistory...)
	r.Materials = append([]Material(nil), r.Materials...)
	r.MaterialIDs = append([]string(nil), r.MaterialIDs...)
	r.Evidence = append([]EvidenceParagraph(nil), r.Evidence...)
	r.CitationWarnings = append([]string(nil), r.CitationWarnings...)
	cloneInput := func(input *CreateRunInput) *CreateRunInput {
		if input == nil {
			return nil
		}
		copy := *input
		copy.Materials = append([]Material(nil), input.Materials...)
		copy.MaterialIDs = append([]string(nil), input.MaterialIDs...)
		copy.SourceIDs = append([]string(nil), input.SourceIDs...)
		copy.TopicIDs = append([]string(nil), input.TopicIDs...)
		return &copy
	}
	r.RetryInput = cloneInput(r.RetryInput)
	r.RequestInput = cloneInput(r.RequestInput)
	if r.Research != nil {
		research := *r.Research
		research.Queries = append([]string(nil), research.Queries...)
		research.Sources = append(research.Sources[:0:0], research.Sources...)
		for i := range research.Sources {
			if research.Sources[i].RerankScore != nil {
				v := *research.Sources[i].RerankScore
				research.Sources[i].RerankScore = &v
			}
			if research.Sources[i].Authority != nil {
				v := *research.Sources[i].Authority
				research.Sources[i].Authority = &v
			}
		}
		r.Research = &research
	}
	return r
}
