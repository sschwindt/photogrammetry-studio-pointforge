package main

import (
	"context"
	"fmt"
	"math"
)

type meshPoint [3]float64
type meshTriangle [3]uint32

type measurementMesh struct {
	vertices []meshPoint
	faces    []meshTriangle
}

func (a meshPoint) sub(b meshPoint) meshPoint {
	return meshPoint{a[0] - b[0], a[1] - b[1], a[2] - b[2]}
}

func (a meshPoint) cross(b meshPoint) meshPoint {
	return meshPoint{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

func (a meshPoint) dot(b meshPoint) float64 {
	return a[0]*b[0] + a[1]*b[1] + a[2]*b[2]
}

func (a meshPoint) length() float64 { return math.Hypot(math.Hypot(a[0], a[1]), a[2]) }

type meshPlane struct {
	normal   meshPoint
	offset   float64
	keepSign float64
}

func prepareMeshPlane(cut MeshCut) (*meshPlane, error) {
	plane := &meshPlane{offset: cut.Coordinate, keepSign: 1}
	if !measurementFinite(cut.Coordinate) {
		return nil, fmt.Errorf("cut coordinate must be finite")
	}
	if cut.Normal == nil {
		switch cut.Axis {
		case "x":
			plane.normal[0] = 1
		case "y":
			plane.normal[1] = 1
		case "z":
			plane.normal[2] = 1
		default:
			return nil, fmt.Errorf("cut axis must be x, y or z")
		}
	} else {
		plane.normal = meshPoint(*cut.Normal)
		length := plane.normal.length()
		if !finitePositive(length) {
			return nil, fmt.Errorf("cut plane normal must be finite and nonzero")
		}
		for i := range plane.normal {
			plane.normal[i] /= length
		}
	}
	switch cut.Keep {
	case "above":
	case "below":
		plane.keepSign = -1
	default:
		return nil, fmt.Errorf("cut side must be above or below")
	}
	return plane, nil
}

func (p meshPlane) distance(v meshPoint) float64 { return v.dot(p.normal) - p.offset }

func (mesh *measurementMesh) clip(ctx context.Context, plane meshPlane) error {
	distances := make([]float64, len(mesh.vertices))
	minDist, maxDist := math.Inf(1), math.Inf(-1)
	for i, point := range mesh.vertices {
		if err := meshContext(ctx, i); err != nil {
			return err
		}
		distance := plane.distance(point)
		if !measurementFinite(distance) {
			return fmt.Errorf("cut plane distances are outside the numeric range")
		}
		distances[i] = distance
		minDist, maxDist = math.Min(minDist, distance), math.Max(maxDist, distance)
	}
	if minDist > 0 || maxDist < 0 {
		return fmt.Errorf("cut plane does not intersect the mesh bounds")
	}
	edgeVertices := make(map[uint64]uint32)
	faces := make([]meshTriangle, 0, len(mesh.faces))
	for i, face := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return err
		}
		var polygon [4]uint32
		n := 0
		prev := face[2]
		for _, next := range face {
			before := distances[prev] * plane.keepSign
			after := distances[next] * plane.keepSign
			if (before < 0 && after > 0) || (before > 0 && after < 0) {
				key, _ := orientedEdge(prev, next)
				idx, found := edgeVertices[key]
				if !found {
					if len(mesh.vertices) >= maxMeasurementVertices {
						return fmt.Errorf("clipped mesh exceeds the %d-vertex measurement limit", maxMeasurementVertices)
					}
					if !measurementFinite(before - after) {
						return fmt.Errorf("cut intersection is outside the numeric range")
					}
					t := before / (before - after)
					a, b := mesh.vertices[prev], mesh.vertices[next]
					point := meshPoint{}
					for k := range point {
						point[k] = (1-t)*a[k] + t*b[k]
					}
					residual := plane.distance(point)
					for k := range point {
						point[k] -= plane.normal[k] * residual
					}
					idx = uint32(len(mesh.vertices))
					mesh.vertices = append(mesh.vertices, point)
					edgeVertices[key] = idx
				}
				polygon[n] = idx
				n++
			}
			if after >= 0 {
				polygon[n] = next
				n++
			}
			prev = next
		}
		for k := 1; k+1 < n; k++ {
			faces = append(faces, meshTriangle{polygon[0], polygon[k], polygon[k+1]})
		}
		if len(faces) > maxMeasurementFaces {
			return fmt.Errorf("clipped mesh exceeds the %d-face measurement limit", maxMeasurementFaces)
		}
	}
	if len(faces) == 0 {
		return fmt.Errorf("cut removes the entire mesh")
	}
	mesh.faces = faces
	return nil
}

type meshParents []uint32

func newMeshParents(size int) meshParents {
	parents := make(meshParents, size)
	for i := range parents {
		parents[i] = uint32(i)
	}
	return parents
}

func (parents meshParents) root(index uint32) uint32 {
	for parents[index] != index {
		parents[index] = parents[parents[index]]
		index = parents[index]
	}
	return index
}

func (parents meshParents) join(a, b uint32) {
	parents[parents.root(b)] = parents.root(a)
}

func (mesh *measurementMesh) filterComponents(ctx context.Context, keepLargest bool) (int, error) {
	parents := newMeshParents(len(mesh.faces))
	edges := make(map[uint64]uint32, len(mesh.faces))
	for i, f := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return 0, err
		}
		for j, a := range f {
			key, _ := orientedEdge(a, f[(j+1)%3])
			if first, present := edges[key]; present {
				parents.join(first, uint32(i))
			} else {
				edges[key] = uint32(i)
			}
		}
	}
	areas := make(map[uint32]float64)
	var largest uint32
	for i, f := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return 0, err
		}
		id := parents.root(uint32(i))
		areas[id] += mesh.twiceArea(f)
		if areas[id] > areas[largest] {
			largest = id
		}
	}
	if len(areas) <= 1 {
		return 0, nil
	}
	if !keepLargest {
		return 0, fmt.Errorf("mesh has %d disconnected components; isolate the sample in a mesh editor or select Keep largest component", len(areas))
	}
	kept := mesh.faces[:0]
	for i, f := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return 0, err
		}
		if parents.root(uint32(i)) == largest {
			kept = append(kept, f)
		}
	}
	mesh.faces = kept
	return len(areas) - 1, nil
}

func orientedEdge(a, b uint32) (uint64, int32) {
	if a < b {
		return uint64(a)<<32 | uint64(b), 1
	}
	return uint64(b)<<32 | uint64(a), -1
}

func (mesh *measurementMesh) seal(ctx context.Context, plane *meshPlane) error {
	boundary, err := mesh.openEdges(ctx)
	if err != nil || len(boundary) == 0 {
		return err
	}
	if plane == nil {
		return fmt.Errorf("mesh is open along %d edges; repair holes or supply a cut that removes them", len(boundary))
	}
	loop, err := mesh.cutLoop(ctx, boundary, *plane)
	if err != nil {
		return err
	}
	if err := mesh.cap(ctx, loop, plane.normal); err != nil {
		return err
	}
	return nil
}

func (mesh *measurementMesh) openEdges(ctx context.Context) (map[uint32]uint32, error) {
	// Each unpaired edge stores the one-based index of its starting face corner,
	// signed by its direction. A mesh vertex can have several face corners.
	const paired = math.MaxInt32
	edges := make(map[uint64]int32, len(mesh.faces))
	fans := newMeshParents(3 * len(mesh.faces))
	for i, face := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return nil, err
		}
		if !finitePositive(mesh.twiceArea(face)) {
			return nil, fmt.Errorf("mesh triangle %d has zero or invalid area", i+1)
		}
		for j, a := range face {
			key, direction := orientedEdge(a, face[(j+1)%3])
			corner := uint32(3*i + j)
			first := edges[key]
			if first == 0 {
				edges[key] = direction * int32(corner+1)
				continue
			}
			if first == paired || first*direction > 0 {
				return nil, fmt.Errorf("mesh has an edge with inconsistent winding or more than two incident triangles")
			}
			previous := uint32(-first*direction - 1)
			// Opposite directions match each edge's start to the other's end.
			fans.join(corner, nextMeshCorner(previous))
			fans.join(nextMeshCorner(corner), previous)
			edges[key] = paired
		}
	}
	vertexFans := make([]uint32, len(mesh.vertices))
	for i, face := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return nil, err
		}
		for j, vertex := range face {
			fan := fans.root(uint32(3*i+j)) + 1
			if vertexFans[vertex] != 0 && vertexFans[vertex] != fan {
				return nil, fmt.Errorf("mesh is non-manifold at vertex %d with disconnected incident faces; repair the mesh before measuring", vertex+1)
			}
			vertexFans[vertex] = fan
		}
	}
	boundary := make(map[uint32]uint32)
	i := 0
	for edge, state := range edges {
		if err := meshContext(ctx, i); err != nil {
			return nil, err
		}
		i++
		if state == paired {
			continue
		}
		a, b := uint32(edge>>32), uint32(edge)
		// Reverse the existing boundary direction to orient the cap.
		if state > 0 {
			a, b = b, a
		}
		if _, present := boundary[a]; present {
			return nil, fmt.Errorf("mesh has a branching boundary; repair the mesh before measuring")
		}
		boundary[a] = b
	}
	return boundary, ctx.Err()
}

func nextMeshCorner(corner uint32) uint32 {
	startOfFace := corner - corner%3
	return startOfFace + (corner+1)%3
}

func (mesh *measurementMesh) cutLoop(ctx context.Context, boundary map[uint32]uint32, plane meshPlane) ([]uint32, error) {
	var start uint32 = math.MaxUint32
	i := 0
	for vertex := range boundary {
		if err := meshContext(ctx, i); err != nil {
			return nil, err
		}
		i++
		point := mesh.vertices[vertex]
		magnitude := math.Abs(point[0]*plane.normal[0]) + math.Abs(point[1]*plane.normal[1]) + math.Abs(point[2]*plane.normal[2]) + math.Abs(plane.offset)
		if math.Abs(plane.distance(point)) > 4e-15*magnitude {
			return nil, fmt.Errorf("mesh has holes outside the cut plane; repair those holes before measuring")
		}
		if vertex < start {
			start = vertex
		}
	}
	loop := make([]uint32, 0, len(boundary))
	for next := start; ; {
		following, present := boundary[next]
		if !present {
			return nil, fmt.Errorf("cut perimeter does not form a closed loop")
		}
		loop = append(loop, next)
		delete(boundary, next)
		if following == start {
			break
		}
		next = following
	}
	if len(boundary) != 0 {
		return nil, fmt.Errorf("cut produces more than one boundary loop; close this cut in a mesh editor")
	}
	if len(loop) < 3 {
		return nil, fmt.Errorf("cut perimeter has fewer than three vertices")
	}
	return loop, nil
}

func (mesh *measurementMesh) cap(ctx context.Context, loop []uint32, normal meshPoint) error {
	if len(loop) > 20000 {
		return fmt.Errorf("cut perimeter exceeds 20,000 vertices; simplify or close it in a mesh editor")
	}
	ax := 0
	for i := 1; i < 3; i++ {
		if math.Abs(normal[i]) > math.Abs(normal[ax]) {
			ax = i
		}
	}
	u, v := (ax+1)%3, (ax+2)%3
	orient := func(ia, ib, ic uint32) float64 {
		a, b, c := mesh.vertices[ia], mesh.vertices[ib], mesh.vertices[ic]
		return (b[u]-a[u])*(c[v]-a[v]) - (b[v]-a[v])*(c[u]-a[u])
	}
	var projectedArea float64
	for i := 1; i+1 < len(loop); i++ {
		projectedArea += orient(loop[0], loop[i], loop[i+1])
	}
	if !finitePositive(math.Abs(projectedArea)) {
		return fmt.Errorf("cut perimeter has zero or invalid projected area")
	}
	winding := math.Copysign(1, projectedArea)
	for len(loop) > 3 {
		if err := ctx.Err(); err != nil {
			return err
		}
		found := false
		for i, b := range loop {
			a, c := loop[(i+len(loop)-1)%len(loop)], loop[(i+1)%len(loop)]
			if orient(a, b, c)*winding <= 0 {
				continue
			}
			containsVertex := false
			for _, p := range loop {
				if p != a && p != b && p != c && orient(a, b, p)*winding >= 0 && orient(b, c, p)*winding >= 0 && orient(c, a, p)*winding >= 0 {
					containsVertex = true
					break
				}
			}
			if containsVertex {
				continue
			}
			mesh.faces = append(mesh.faces, meshTriangle{a, b, c})
			loop = append(loop[:i], loop[i+1:]...)
			found = true
			break
		}
		if !found {
			return fmt.Errorf("unable to triangulate the cut perimeter; inspect it for crossing or duplicate points")
		}
	}
	if orient(loop[0], loop[1], loop[2])*winding <= 0 {
		return fmt.Errorf("final cut-cap triangle has zero or inconsistent area")
	}
	mesh.faces = append(mesh.faces, meshTriangle{loop[0], loop[1], loop[2]})
	return nil
}

func (mesh *measurementMesh) twiceArea(f meshTriangle) float64 {
	a, b, c := mesh.vertices[f[0]], mesh.vertices[f[1]], mesh.vertices[f[2]]
	return b.sub(a).cross(c.sub(a)).length()
}

func (mesh *measurementMesh) geometry(ctx context.Context) (measurementBounds, float64, float64, error) {
	if len(mesh.faces) == 0 {
		return measurementBounds{}, 0, 0, fmt.Errorf("mesh has no triangles")
	}
	origin := mesh.vertices[mesh.faces[0][0]]
	bounds := measurementBounds{Min: origin, Max: origin}
	var area, volume, areaCarry, volumeCarry float64
	for i, face := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return measurementBounds{}, 0, 0, err
		}
		a, b, c := mesh.vertices[face[0]], mesh.vertices[face[1]], mesh.vertices[face[2]]
		for k := range a {
			bounds.Min[k] = math.Min(bounds.Min[k], math.Min(a[k], math.Min(b[k], c[k])))
			bounds.Max[k] = math.Max(bounds.Max[k], math.Max(a[k], math.Max(b[k], c[k])))
		}
		accumulateMesh(&area, &areaCarry, b.sub(a).cross(c.sub(a)).length()/2)
		accumulateMesh(&volume, &volumeCarry, a.sub(origin).dot(b.sub(origin).cross(c.sub(origin)))/6)
	}
	return bounds, area, math.Abs(volume), nil
}

func accumulateMesh(sum, carry *float64, value float64) {
	adjusted := value - *carry
	next := *sum + adjusted
	*carry = (next - *sum) - adjusted
	*sum = next
}

func meshContext(ctx context.Context, index int) error {
	if index%1024 == 0 {
		return ctx.Err()
	}
	return nil
}
